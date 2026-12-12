package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/rpc"
	"github.com/gotd/td/tgerr"

	"tg-client/internal/config"
)

func TestCalculateFixedTime(t *testing.T) {
	loc := time.FixedZone("SGT", 8*60*60)
	now := time.Date(2026, 8, 24, 8, 0, 0, 0, loc)
	rule := config.ScheduledMessageRule{Time: "09:30:00"}
	got, err := calculateNext(rule, now, "", func(int64) (int64, error) { return 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 8, 24, 9, 30, 0, 0, loc)
	if !got.at.Equal(want) || got.cycle != "2026-08-24" {
		t.Fatalf("got %v (%s)", got.at, got.cycle)
	}

	got, err = calculateNext(rule, now, "2026-08-24", func(int64) (int64, error) { return 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.cycle != "2026-08-25" {
		t.Fatalf("expected next day, got %s", got.cycle)
	}
}

func TestCalculateRandomWindowFromNow(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 8, 24, 15, 0, 0, 0, loc)
	rule := config.ScheduledMessageRule{TimeRange: &config.TimeRange{Start: "14:00:00", End: "16:00:00"}}
	got, err := calculateNext(rule, now, "", func(n int64) (int64, error) { return n - 1, nil })
	if err != nil {
		t.Fatal(err)
	}
	if !got.at.Equal(time.Date(2026, 8, 24, 16, 0, 0, 0, loc)) {
		t.Fatalf("got %v", got.at)
	}
}

func TestCalculateOvernightWindow(t *testing.T) {
	now := time.Date(2026, 8, 25, 0, 30, 0, 0, time.UTC)
	rule := config.ScheduledMessageRule{TimeRange: &config.TimeRange{Start: "23:00:00", End: "01:00:00"}}
	got, err := calculateNext(rule, now, "", func(int64) (int64, error) { return 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.cycle != "2026-08-24" || !got.at.After(now) {
		t.Fatalf("got cycle %s at %v", got.cycle, got.at)
	}
}

func TestPermanentRPCError(t *testing.T) {
	if !isPermanentRPCError(fmt.Errorf("send failed: %w", tgerr.New(400, "CHANNEL_INVALID"))) {
		t.Fatal("CHANNEL_INVALID should not be retried every minute")
	}
	if isPermanentRPCError(fmt.Errorf("send failed: %w", tgerr.New(500, "INTERNAL"))) {
		t.Fatal("server errors should remain retryable")
	}
	if isPermanentRPCError(fmt.Errorf("send failed: %w", tgerr.New(420, "FLOOD_WAIT_60"))) {
		t.Fatal("flood waits should remain retryable")
	}
}

type lostResultSender struct {
	attempts []time.Time
}

func (s *lostResultSender) SendMessage(context.Context, int64, string) error {
	s.attempts = append(s.attempts, time.Now())
	return fmt.Errorf("send: %w: %w", rpc.ErrResultLost, context.Canceled)
}

func TestLostResultSkipsOnlyCurrentCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		sender := &lostResultSender{}
		scheduler := New(nil, time.UTC, "", sender, slog.New(slog.DiscardHandler))
		rule := config.ScheduledMessageRule{ID: "daily", Time: "01:00:00"}
		go scheduler.runRule(ctx, rule)
		time.Sleep(26 * time.Hour)
		synctest.Wait()
		if len(sender.attempts) != 2 || sender.attempts[1].Sub(sender.attempts[0]) != 24*time.Hour {
			t.Fatalf("expected one attempt each day, got %v", sender.attempts)
		}
		if cycle := scheduler.state.lastCycle(rule.ID); cycle != "" {
			t.Fatalf("unconfirmed delivery marked sent for %s", cycle)
		}
	})
}
