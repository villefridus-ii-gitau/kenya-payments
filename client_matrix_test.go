package kenyapayments_test

import (
	"context"
	"reflect"
	"sync"
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func zeroArg(t reflect.Type) reflect.Value {
	if t.Kind() == reflect.Interface && t.Implements(reflect.TypeOf((*context.Context)(nil)).Elem()) {
		return reflect.ValueOf(context.Background())
	}
	return reflect.Zero(t)
}

func callArgs(method reflect.Method, receiver reflect.Value) []reflect.Value {
	// reflect.Type from Type.Method excludes the receiver; Method.Func expects
	// it as argument 0.
	args := make([]reflect.Value, method.Type.NumIn())
	args[0] = receiver
	for j := 1; j < method.Type.NumIn(); j++ {
		args[j] = zeroArg(method.Type.In(j))
	}
	return args
}

func safeCall(t *testing.T, method reflect.Method, receiver reflect.Value) {
	t.Helper()
	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("panic: %v", rec)
		}
	}()
	method.Func.Call(callArgs(method, receiver))
}

// TestEveryClientAndHubMethodIsMisuseSafe enumerates the full exported surface
// by reflection: nil clients, partially configured clients, nil hubs and
// partially configured hubs must all return errors or no-ops, never panic.
func TestEveryClientAndHubMethodIsMisuseSafe(t *testing.T) {
	clientType := reflect.TypeOf((*kp.Client)(nil))
	receivers := []struct {
		name string
		v    reflect.Value
	}{
		{"nil-client", reflect.ValueOf((*kp.Client)(nil))},
		{"empty-client", reflect.ValueOf(&kp.Client{})},
		{"partial-hub", reflect.ValueOf(&kp.Client{Hub: &kp.Hub{}})},
	}
	for i := 0; i < clientType.NumMethod(); i++ {
		method := clientType.Method(i)
		for _, recv := range receivers {
			t.Run(method.Name+"/"+recv.name, func(t *testing.T) {
				safeCall(t, method, recv.v)
			})
		}
	}

	hubType := reflect.TypeOf((*kp.Hub)(nil))
	for i := 0; i < hubType.NumMethod(); i++ {
		method := hubType.Method(i)
		t.Run("Hub/"+method.Name+"/nil", func(t *testing.T) {
			safeCall(t, method, reflect.ValueOf((*kp.Hub)(nil)))
		})
		t.Run("Hub/"+method.Name+"/empty", func(t *testing.T) {
			safeCall(t, method, reflect.ValueOf(&kp.Hub{}))
		})
	}
}

// TestConcurrentMisuseCallsNeverPanic exercises the same matrix concurrently,
// where partially configured state could be observed mid-initialization.
func TestConcurrentMisuseCallsNeverPanic(t *testing.T) {
	clientType := reflect.TypeOf((*kp.Client)(nil))
	client := &kp.Client{Hub: &kp.Hub{}}
	var wg sync.WaitGroup
	panics := make(chan any, 256)
	for i := 0; i < clientType.NumMethod(); i++ {
		method := clientType.Method(i)
		for n := 0; n < 4; n++ {
			wg.Add(1)
			go func(m reflect.Method) {
				defer wg.Done()
				defer func() {
					if rec := recover(); rec != nil {
						panics <- rec
					}
				}()
				m.Func.Call(callArgs(m, reflect.ValueOf(client)))
			}(method)
		}
	}
	wg.Wait()
	close(panics)
	for rec := range panics {
		t.Fatalf("concurrent misuse panic: %v", rec)
	}
}
