package own

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

type fakeDriver struct{ cfg Config }

func (fakeDriver) Start(context.Context, StartOpts) error                        { return nil }
func (fakeDriver) Send(context.Context, string, string) error                    { return nil }
func (fakeDriver) Answer(context.Context, string, string, json.RawMessage) error { return nil }
func (fakeDriver) Interrupt(context.Context, string) error                       { return nil }
func (fakeDriver) Events() <-chan Event                                          { return nil }
func (fakeDriver) Stop(context.Context) error                                    { return nil }

func TestDriverRegistry(t *testing.T) {
	t.Cleanup(func() { delete(drivers, "fake") })
	Register("fake", func(c Config) Driver { return fakeDriver{c} })

	d, err := NewDriver("fake", Config{Account: "max", Home: "/h"})
	if err != nil || d.(fakeDriver).cfg.Home != "/h" {
		t.Fatalf("NewDriver = %+v %v", d, err)
	}
	if _, err := NewDriver("nope", Config{}); err == nil {
		t.Fatal("NewDriver of an unregistered provider succeeded")
	}
	if !slices.Contains(Providers(), "fake") || !slices.IsSorted(Providers()) {
		t.Fatalf("Providers = %v", Providers())
	}

	defer func() {
		if recover() == nil {
			t.Fatal("second Register of the same provider did not panic")
		}
	}()
	Register("fake", func(c Config) Driver { return fakeDriver{c} })
}
