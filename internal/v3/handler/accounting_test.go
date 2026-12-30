package handlerv3

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ton-connect/bridge/internal/analytics"
	"github.com/ton-connect/bridge/internal/ntp"
	"github.com/ton-connect/bridge/tonmetrics"
)

type subscriptionLog struct {
	mu      sync.Mutex
	entries []any
}

func (l *subscriptionLog) TryAdd(v any) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, v)
	return true
}

func TestOverlappingSessionAccounting(t *testing.T) {
	events := &subscriptionLog{}
	h := NewHandler(nil, time.Minute, nil, ntp.NewLocalTimeProvider(), events, analytics.NewEventBuilder("", "", "", "", ""))
	start := make(chan struct{})
	var group sync.WaitGroup
	const sessions = 32
	for i := range sessions {
		group.Go(func() {
			trace := fmt.Sprint(i)
			<-start
			s := h.CreateSession([]string{"shared", trace, "shared"}, 0, trace)
			h.removeConnection(s, trace)
			activeConnectionMetric.Dec()
		})
	}
	close(start)
	group.Wait()
	started, ended := map[string][]string{}, map[string][]string{}
	for _, item := range events.entries {
		switch v := item.(type) {
		case tonmetrics.BridgeEventsClientSubscribedEvent:
			started[*v.TraceId] = append(started[*v.TraceId], *v.ClientId)
		case tonmetrics.BridgeEventsClientUnsubscribedEvent:
			ended[*v.TraceId] = append(ended[*v.TraceId], *v.ClientId)
		default:
			t.Fatalf("unexpected event %T", v)
		}
	}
	if len(events.entries) != sessions*6 {
		t.Fatalf("events %d", len(events.entries))
	}
	for i := range sessions {
		trace := fmt.Sprint(i)
		want := []string{"shared", trace, "shared"}
		if !slices.Equal(started[trace], want) || !slices.Equal(ended[trace], want) {
			t.Errorf("trace %s: subscriptions %v, removals %v", trace, started[trace], ended[trace])
		}
	}
}
