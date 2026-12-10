package notify

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeNotifier struct {
	name string
	fn   func(ctx context.Context, m Message) error
}

func (f *fakeNotifier) Name() string { return f.name }

func (f *fakeNotifier) Notify(ctx context.Context, m Message) error {
	return f.fn(ctx, m)
}

func TestMultiNotifierName(t *testing.T) {
	mn := &MultiNotifier{}
	if got := mn.Name(); got != "multi" {
		t.Fatalf("Name() = %q, want %q", got, "multi")
	}
}

func TestMultiNotifierAllSucceed(t *testing.T) {
	var got []string
	mn := &MultiNotifier{
		Notifiers: []Notifier{
			&fakeNotifier{name: "a", fn: func(_ context.Context, m Message) error {
				got = append(got, "a:"+m.Title)
				return nil
			}},
			nil, // nil entries must be ignored safely
			&fakeNotifier{name: "b", fn: func(_ context.Context, m Message) error {
				got = append(got, "b:"+m.Title)
				return nil
			}},
		},
	}

	err := mn.Notify(context.Background(), Message{Title: "OK", Body: "all good", Severity: "info"})
	if err != nil {
		t.Fatalf("Notify() unexpected error: %v", err)
	}
	if len(got) != 2 || got[0] != "a:OK" || got[1] != "b:OK" {
		t.Fatalf("calls = %v, want [a:OK b:OK]", got)
	}
}

func TestMultiNotifierIsolatesFailures(t *testing.T) {
	errBoom := errors.New("boom")
	secondCalled := false

	mn := &MultiNotifier{
		Notifiers: []Notifier{
			&fakeNotifier{name: "failing", fn: func(_ context.Context, _ Message) error {
				return errBoom
			}},
			&fakeNotifier{name: "healthy", fn: func(_ context.Context, _ Message) error {
				secondCalled = true
				return nil
			}},
		},
	}

	err := mn.Notify(context.Background(), Message{Title: "Alert", Body: "disk 90%", Severity: "warning"})
	if !secondCalled {
		t.Fatal("expected second notifier to be called despite first failing")
	}
	if err == nil {
		t.Fatal("expected combined error, got nil")
	}
	if !errors.Is(err, errBoom) {
		t.Fatalf("expected error to wrap %v, got %v", errBoom, err)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected error string to contain %q, got %q", "boom", err.Error())
	}
}

func TestMultiNotifierIndependentTimeouts(t *testing.T) {
	secondCalled := false
	var secondCtxErr error

	mn := &MultiNotifier{
		Timeout: 25 * time.Millisecond,
		Notifiers: []Notifier{
			&fakeNotifier{name: "slow", fn: func(ctx context.Context, _ Message) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(500 * time.Millisecond):
					return errors.New("slow notifier did not time out")
				}
			}},
			&fakeNotifier{name: "fast", fn: func(ctx context.Context, _ Message) error {
				secondCalled = true
				secondCtxErr = ctx.Err()
				return nil
			}},
		},
	}

	err := mn.Notify(context.Background(), Message{Title: "Timeout test", Body: "body", Severity: "critical"})
	if !secondCalled {
		t.Fatal("expected fast notifier to still run after slow notifier timed out")
	}
	if secondCtxErr != nil {
		t.Fatalf("expected fast notifier to receive fresh non-expired ctx, got %v", secondCtxErr)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded in error, got %v", err)
	}
}

func TestMultiNotifierDefaultTimeout(t *testing.T) {
	mn := &MultiNotifier{}
	if got := mn.perNotifierTimeout(); got != 10*time.Second {
		t.Fatalf("perNotifierTimeout() = %v, want 10s", got)
	}
}

func TestFormatTitle(t *testing.T) {
	tests := []struct {
		name string
		msg  Message
		want string
	}{
		{name: "critical", msg: Message{Title: "Backup failed", Severity: "critical"}, want: "[CRITICAL] Backup failed"},
		{name: "warning", msg: Message{Title: "Backup late", Severity: "warning"}, want: "[WARNING] Backup late"},
		{name: "info", msg: Message{Title: "Weekly summary", Severity: "info"}, want: "[INFO] Weekly summary"},
		{name: "empty severity", msg: Message{Title: "Plain"}, want: "Plain"},
		{name: "unknown severity", msg: Message{Title: "Plain", Severity: "debug"}, want: "Plain"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatTitle(tc.msg); got != tc.want {
				t.Fatalf("formatTitle() = %q, want %q", got, tc.want)
			}
		})
	}
}
