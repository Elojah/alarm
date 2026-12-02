package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"

	"github.com/elojah/modbus"
	"github.com/elojah/mqtt"
)

const (
	// timesOut is the read of warmingUp that the probe never answers.
	timesOut = 6
	// gatewayID is the gateway's MQTT client identifier, which the cloud refuses the first time.
	gatewayID = "gateway"
)

// warmingUp is what the probe reads, in turn: a machine warming up.
var warmingUp = []tenths{
	200, 201, 200, 202, 206, 211, 0, 224, 230, 235,
	239, 242, 244, 245, 246, 246, 245, 246, 247, 246,
	248, 251, 253, 252, 254, 253, 255, 256, 254, 255,
}

// thermometer simulates the probe, a Modbus device: each read of input register temperatureRegister returns the next of
// warmingUp, but read timesOut, which it never answers. It has nothing else.
type thermometer struct {
	mu    sync.Mutex
	reads int
}

func (t *thermometer) ReadRegisters(_ context.Context, _ uint8, table modbus.Table, address, quantity uint16) ([]uint16, error) {
	if table != modbus.InputRegisters {
		return nil, modbus.ErrIllegalFunction
	}
	if address != temperatureRegister || quantity != 1 {
		return nil, modbus.ErrIllegalDataAddress
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	i := t.reads % len(warmingUp)
	t.reads++
	if i == timesOut {
		return nil, modbus.ErrNoResponse
	}

	return []uint16{uint16(warmingUp[i])}, nil //nolint:gosec // A register holds a signed value as its bits.
}

func (t *thermometer) ReadBits(context.Context, uint8, modbus.Table, uint16, uint16) ([]bool, error) {
	return nil, modbus.ErrIllegalFunction
}

func (t *thermometer) WriteBits(context.Context, uint8, uint16, []bool) error {
	return modbus.ErrIllegalFunction
}

func (t *thermometer) WriteRegisters(context.Context, uint8, uint16, []uint16) error {
	return modbus.ErrIllegalFunction
}

// disk fakes a LocalStore, with a line for each transaction: how many readings, from when to when since the first.
type disk struct {
	lines []string
	first reading
}

func (d *disk) Save(_ context.Context, readings []reading) error {
	if len(d.lines) == 0 {
		d.first = readings[0]
	}
	from, to := readings[0].At.Sub(d.first.At), readings[len(readings)-1].At.Sub(d.first.At)
	d.lines = append(d.lines, fmt.Sprintf("local: saved %d readings, %v to %v", len(readings), from, to))

	return nil
}

// cloud simulates the cloud: an MQTT broker, which refuses the gateway's first connection as unavailable, and a
// subscriber to topic, with a line for that refusal and for each batch it gets.
type cloud struct {
	broker     *mqtt.Broker
	subscriber *mqtt.Conn
	// serve serves a connection with the broker until stop.
	serve func(conn net.Conn)
	stop  context.CancelFunc
	// got gets a value for each batch.
	got chan struct{}

	mu      sync.Mutex
	lines   []string
	refused bool
}

func newCloud() *cloud {
	ctx, stop := context.WithCancel(context.Background())
	c := &cloud{stop: stop, got: make(chan struct{}, 64)}
	c.broker = mqtt.NewBroker(mqtt.WithAuthenticate(c.authenticate))
	c.serve = func(conn net.Conn) { go func() { _ = c.broker.ServeConn(ctx, conn) }() }
	subscriber, err := c.connect(ctx, mqtt.WithClientID("cloud"), mqtt.WithHandler(c.receive))
	if err != nil {
		log.Fatal(err)
	}
	if _, err := subscriber.Subscribe(ctx, mqtt.Subscription{Filter: topic, QoS: mqtt.AtLeastOnce}); err != nil {
		log.Fatal(err)
	}
	c.subscriber = subscriber

	return c
}

// dial connects the gateway to the cloud's broker.
func (c *cloud) dial(ctx context.Context) (*mqtt.Conn, error) {
	return c.connect(ctx, mqtt.WithClientID(gatewayID))
}

// connect connects to the broker over net.Pipe, as mqtt.Dial would over TCP.
func (c *cloud) connect(ctx context.Context, options ...mqtt.Option) (*mqtt.Conn, error) {
	client, server := net.Pipe()
	c.serve(server)

	return mqtt.Connect(ctx, client, options...)
}

func (c *cloud) authenticate(clientID, _ string, _ []byte) mqtt.ConnectCode {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clientID == gatewayID && !c.refused {
		c.refused = true
		c.lines = append(c.lines, "cloud: unavailable")

		return mqtt.ServerUnavailable
	}

	return mqtt.Accepted
}

func (c *cloud) receive(m mqtt.Message) {
	defer func() { c.got <- struct{}{} }()
	var readings []reading
	if err := json.Unmarshal(m.Payload, &readings); err != nil {
		log.Println(err)

		return
	}
	temperatures := make([]string, 0, len(readings))
	for _, r := range readings {
		temperatures = append(temperatures, r.Temperature.String())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, "cloud: sent "+strings.Join(temperatures, ", "))
}

// close waits until the subscriber got n batches, then stops the cloud, and returns its lines.
func (c *cloud) close(n int) []string {
	for range n {
		<-c.got
	}
	if err := c.subscriber.Close(); err != nil {
		log.Fatal(err)
	}
	c.stop()
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.lines
}
