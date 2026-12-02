package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sync"

	"github.com/elojah/modbus"
	"github.com/elojah/mqtt"
)

// startingUp is what the sensor reads, in turn, in tenths of mm/s: a pump idling, starting, running, then stopping.
var startingUp = []uint16{2, 3, 38, 41, 45, 44, 46, 43, 45, 44, 21, 12, 6, 3, 2}

// accelerometer simulates the vibration sensor, a Modbus device: each read of input register velocityRegister returns
// the next of startingUp. It has nothing else.
type accelerometer struct {
	mu    sync.Mutex
	reads int
}

func (a *accelerometer) ReadRegisters(_ context.Context, _ uint8, table modbus.Table, address, quantity uint16) ([]uint16, error) {
	if table != modbus.InputRegisters {
		return nil, modbus.ErrIllegalFunction
	}
	if address != velocityRegister || quantity != 1 {
		return nil, modbus.ErrIllegalDataAddress
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v := startingUp[a.reads%len(startingUp)]
	a.reads++

	return []uint16{v}, nil
}

func (a *accelerometer) ReadBits(context.Context, uint8, modbus.Table, uint16, uint16) ([]bool, error) {
	return nil, modbus.ErrIllegalFunction
}

func (a *accelerometer) WriteBits(context.Context, uint8, uint16, []bool) error {
	return modbus.ErrIllegalFunction
}

func (a *accelerometer) WriteRegisters(context.Context, uint8, uint16, []uint16) error {
	return modbus.ErrIllegalFunction
}

// disk fakes a LocalStore, with a line for each sample: when since the first, and what.
type disk struct {
	lines []string
	first sample
}

func (d *disk) Save(_ context.Context, samples []sample) error {
	if len(d.lines) == 0 {
		d.first = samples[0]
	}
	for _, s := range samples {
		d.lines = append(d.lines, fmt.Sprintf("local: %v, %s", s.At.Sub(d.first.At), s))
	}

	return nil
}

// cloud simulates the cloud: an MQTT broker, and a subscriber to topic, with a line for each sample it gets: what, and
// when since the first.
type cloud struct {
	broker     *mqtt.Broker
	subscriber *mqtt.Conn
	// serve serves a connection with the broker until stop.
	serve func(conn net.Conn)
	stop  context.CancelFunc
	// got gets a value for each sample.
	got chan struct{}

	mu    sync.Mutex
	lines []string
	first sample
}

func newCloud() *cloud {
	ctx, stop := context.WithCancel(context.Background())
	c := &cloud{broker: mqtt.NewBroker(), stop: stop, got: make(chan struct{}, 64)}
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
	return c.connect(ctx, mqtt.WithClientID("gateway"))
}

// connect connects to the broker over net.Pipe, as mqtt.Dial would over TCP.
func (c *cloud) connect(ctx context.Context, options ...mqtt.Option) (*mqtt.Conn, error) {
	client, server := net.Pipe()
	c.serve(server)

	return mqtt.Connect(ctx, client, options...)
}

func (c *cloud) receive(m mqtt.Message) {
	defer func() { c.got <- struct{}{} }()
	var s sample
	if err := json.Unmarshal(m.Payload, &s); err != nil {
		log.Println(err)

		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.lines) == 0 {
		c.first = s
	}
	c.lines = append(c.lines, fmt.Sprintf("cloud: %s at %v", s, s.At.Sub(c.first.At)))
}

// close waits until the subscriber got n samples, then stops the cloud, and returns its lines.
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
