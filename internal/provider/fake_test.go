package provider

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// fillNonZero sets v, and everything reachable from it, to a non-zero value:
// strings, numbers and bools get a fixed value, and slices, pointers and maps
// get one element. Only exported fields are set, as the copy is made from them.
// It fails the test on a kind it cannot fill (channels, funcs, interfaces,
// arrays and the like) and on a struct with no exported fields (time.Time, for
// one), so that no field is silently left zero and escapes the copy check.
func fillNonZero(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fillNonZero(t, s.Index(0))
		v.Set(s)
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fillNonZero(t, p.Elem())
		v.Set(p)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k := reflect.New(v.Type().Key()).Elem()
		e := reflect.New(v.Type().Elem()).Elem()
		fillNonZero(t, k)
		fillNonZero(t, e)
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.Struct:
		filled := 0
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				fillNonZero(t, v.Field(i))
				filled++
			}
		}
		if filled == 0 {
			t.Fatalf("fillNonZero: struct %s has no exported fields to fill", v.Type())
		}
	default:
		t.Fatalf("fillNonZero: unhandled kind %s (type %s); add a case above", v.Kind(), v.Type())
	}
}

// TestDeepCopyRequestCoversEveryField fails when a field is added to Request,
// or to a type it holds, and deepCopyRequest does not copy it: the Fake would
// then record a request that differs from the one it was given.
func TestDeepCopyRequestCoversEveryField(t *testing.T) {
	var req Request
	fillNonZero(t, reflect.ValueOf(&req).Elem())

	got := deepCopyRequest(req)
	if !reflect.DeepEqual(got, req) {
		t.Errorf("deepCopyRequest dropped or changed a field:\n got  %+v\n want %+v", got, req)
	}
}

// TestFakeEmitsEveryEventType proves the Fake can emit every StreamEvent type
// defined by the Provider interface, and that a blocking turn holds open until
// its context is cancelled.
func TestFakeEmitsEveryEventType(t *testing.T) {
	t.Run("all event types", func(t *testing.T) {
		fake := NewFake(
			Turn{
				Thinking:  []Thinking{{Text: "thinking"}},
				Text:      "hello",
				ToolCalls: []ToolCall{{ID: "call_1", Name: "read_file", Input: []byte(`{"path":"/etc/hosts"}`)}},
				Usage:     Usage{InputTokens: 10, OutputTokens: 5},
			},
			Turn{Err: errors.New("scripted failure"), FailAfter: 0},
		)

		var events []StreamEvent
		if err := fake.Stream(context.Background(), Request{Model: "test"}, func(e StreamEvent) {
			events = append(events, e)
		}); err != nil {
			t.Fatalf("first stream failed: %v", err)
		}
		if err := fake.Stream(context.Background(), Request{Model: "test"}, func(e StreamEvent) {
			events = append(events, e)
		}); err == nil {
			t.Fatal("second stream expected an error")
		}

		got := make(map[EventType]struct{}, len(events))
		for _, e := range events {
			got[e.Type] = struct{}{}
		}
		want := []EventType{
			EventThinkingDelta,
			EventThinkingDone,
			EventTextDelta,
			EventToolCallStart,
			EventToolCallDelta,
			EventToolCallEnd,
			EventMessageDone,
			EventError,
		}
		for _, typ := range want {
			if _, ok := got[typ]; !ok {
				t.Errorf("missing event type %v", typ)
			}
		}
	})

	t.Run("blocks until cancelled", func(t *testing.T) {
		fake := NewFake(Turn{BlockUntilCancel: true})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)

		go func() {
			err := fake.Stream(ctx, Request{Model: "test"}, func(e StreamEvent) {
				t.Errorf("unexpected event %v", e)
			})
			done <- err
		}()

		// Give the goroutine time to reach the blocking select.
		time.Sleep(10 * time.Millisecond)
		select {
		case <-done:
			t.Fatal("stream returned before cancellation")
		default:
		}

		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want context.Canceled", err)
			}
		case <-time.After(time.Second):
			t.Fatal("stream did not return after cancellation")
		}
	})
}
