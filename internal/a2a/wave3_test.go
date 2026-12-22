package a2a

import (
	"fmt"
	"testing"
)

func TestEvictOldTasksRemovesOldestFirst(t *testing.T) {
	s := NewServer(AgentCard{Name: "test"})
	for i := 0; i < 505; i++ {
		id := fmt.Sprintf("t-%04d", i)
		s.tasks[id] = &Task{
			ID: id,
			Status: TaskStatus{
				State:     TaskStateCompleted,
				Timestamp: fmt.Sprintf("2026-01-01T00:%02d:%02dZ", i/60, i%60),
			},
		}
	}
	s.mu.Lock()
	s.evictOldTasks()
	s.mu.Unlock()

	if len(s.tasks) != 500 {
		t.Fatalf("len(tasks) = %d, want 500", len(s.tasks))
	}
	if _, ok := s.tasks["t-0000"]; ok {
		t.Fatal("oldest task t-0000 should have been evicted")
	}
	if _, ok := s.tasks["t-0504"]; !ok {
		t.Fatal("newest task t-0504 must be preserved")
	}
}

func TestRouteSkillTurkishUTF8Safe(t *testing.T) {
	s := NewServer(AgentCard{Name: "test"})
	noop := func(ctx SkillContext) (string, error) { return "ok", nil }
	s.RegisterSkill("code-analysis", noop)
	s.RegisterSkill("ask-rag", noop)
	if got := s.routeSkill("bu bağımlılık ve özetle nedir", nil); got != "code-analysis" {
		t.Fatalf("routeSkill Turkish = %q, want code-analysis", got)
	}
}
