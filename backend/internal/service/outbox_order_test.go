package service

import (
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

func TestKeepOrderSeparatesTiedTimestamps(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 1200, time.UTC)
	later := base.Add(time.Millisecond)
	var msgs []*database.OutboxMessage
	// Same instant, same microsecond, a clock step back, then a real gap.
	for _, at := range []time.Time{base, base, base.Add(300), base.Add(-time.Second), later} {
		msgs = append(msgs, &database.OutboxMessage{CreatedAt: at})
	}
	keepOrder(msgs)
	for i := 1; i < len(msgs); i++ {
		if !msgs[i].CreatedAt.Truncate(time.Microsecond).After(msgs[i-1].CreatedAt.Truncate(time.Microsecond)) {
			t.Fatalf("message %d is not after message %d", i, i-1)
		}
	}
	if !msgs[4].CreatedAt.Equal(later.Truncate(time.Microsecond)) {
		t.Fatal("distinct timestamps must stay as they are")
	}
}
