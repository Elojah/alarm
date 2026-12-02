//go:build !tinygo

// TinyGo has no runtime.PanicNilError: a panic(nil) recovers as nil, which Recover takes for no panic, so this test runs
// under Go only.

package middleware_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/elojah/alarm/middleware"
)

// A panic(nil) is reported, as a *runtime.PanicNilError.
func TestRecover_PanicNil(t *testing.T) {
	t.Parallel()

	var got any
	recovered := func(_ context.Context, _ time.Time, v any) { got = v }
	middleware.Recover(recovered)(func(context.Context, time.Time) { panic(nil) })(t.Context(), time.Unix(1, 0))
	if _, ok := got.(*runtime.PanicNilError); !ok {
		t.Errorf("got recovered %v, want a *runtime.PanicNilError", got)
	}
}
