package unified

import (
	"context"
	"filesearch/internal/plugin"
	"fmt"
	"testing"
	"time"
)

type source struct {
	plugin.SearchProvider
	id    string
	delay time.Duration
	score float64
	fail  bool
}

func (s source) ID() string   { return s.id }
func (s source) Name() string { return s.id }
func (s source) HealthCheck(context.Context) plugin.ProviderHealth {
	return plugin.ProviderHealth{Available: true}
}
func (s source) SupportedFilterIDs() []string { return nil }
func (s source) QueryCapabilities() plugin.QueryCapabilities {
	return plugin.QueryCapabilities{Regex: true, CaseSensitive: true}
}
func (s source) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.fail {
		return fmt.Errorf("source failed")
	}
	emit(plugin.SearchEvent{Type: "hit", Data: plugin.SearchHit{ID: s.id, RelPath: "/Docs/" + s.id, Score: s.score}})
	return nil
}
func TestStreamingThenGlobalTopLimitAndFailure(t *testing.T) {
	p := New(source{id: "fast", score: 1}, source{id: "slow", delay: 100 * time.Millisecond, score: 9}, source{id: "broken", fail: true})
	cq := &plugin.CompiledQuery{SortBy: "relevance", SortOrder: "desc", Limit: 1}
	started := time.Now()
	var first time.Duration
	var final []plugin.SearchHit
	warn := false
	err := p.Execute(context.Background(), cq, func(ev plugin.SearchEvent) {
		switch ev.Type {
		case "hit":
			if first == 0 {
				first = time.Since(started)
			}
		case "snapshot":
			final = ev.Data.([]plugin.SearchHit)
		case "stage":
			if m := ev.Data.(map[string]any); m["warning"] != nil {
				warn = true
			}
		}
	})
	if err != nil || first >= 80*time.Millisecond || len(final) != 1 || final[0].ID != "slow" || !warn {
		t.Fatalf("err=%v first=%v final=%+v warn=%v", err, first, final, warn)
	}
}
func TestSourceTimeoutPreservesOtherResults(t *testing.T) {
	p := New(source{id: "fast", score: 1}, source{id: "timeout", delay: time.Second})
	p.timeout = 20 * time.Millisecond
	var hits []plugin.SearchHit
	warn := false
	err := p.Execute(context.Background(), &plugin.CompiledQuery{Limit: 20, SortBy: "relevance"}, func(ev plugin.SearchEvent) {
		if ev.Type == "snapshot" {
			hits = ev.Data.([]plugin.SearchHit)
		}
		if ev.Type == "stage" {
			if m := ev.Data.(map[string]any); m["warning"] != nil {
				warn = true
			}
		}
	})
	if err != nil || len(hits) != 1 || !warn {
		t.Fatalf("err=%v hits=%v warn=%v", err, hits, warn)
	}
}
