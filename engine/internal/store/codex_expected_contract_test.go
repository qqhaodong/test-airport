package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func codexFixtureView(t *testing.T, id, status string, ids ...string) []byte {
	t.Helper()
	a := []map[string]string{}
	for _, n := range ids {
		a = append(a, map[string]string{"nodeId": n})
	}
	b, e := json.Marshal(map[string]any{"id": id, "status": status, "completed": len(ids), "total": 4, "results": a, "clientRequestId": "client"})
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestCodexExpectedCheckpointContract(t *testing.T) {
	ctx := context.Background()
	const id = "run"
	init := codexFixtureView(t, id, "running")
	a := codexFixtureView(t, id, "running", "A")
	ab := codexFixtureView(t, id, "running", "A", "B")
	bc := codexFixtureView(t, id, "running", "B", "C")
	b := codexFixtureView(t, id, "running", "B")
	setup := func(t *testing.T) (*Store, *Store, string) {
		t.Helper()
		db := filepath.Join(t.TempDir(), "fixture.sqlite")
		s, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		q, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = s.Close(); _ = q.Close() })
		if e := s.SaveCheckRun(ctx, CheckRun{ID: id, ClientRequestID: "client", Status: "running", CreatedAt: time.Unix(42, 0), Payload: init}); e != nil {
			t.Fatal(e)
		}
		return s, q, db
	}
	read := func(t *testing.T, q *Store, want []byte) {
		t.Helper()
		row, e := q.GetCheckRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(row.Payload, want) {
			t.Fatalf("want=%s got=%s", want, row.Payload)
		}
	}
	t.Run("VisibleWhileWriterOpenAndRetainedOnReconcile", func(t *testing.T) {
		s, q, db := setup(t)
		if e := codexFixtureUpdate(s, ctx, id, init, 2, ab); e != nil {
			t.Fatal(e)
		}
		read(t, q, ab)
		r, e := q.FindCheckRunByClientRequestID(ctx, "client")
		if e != nil || !r.CreatedAt.Equal(time.Unix(42, 0)) {
			t.Fatalf("identity/created: %v %v", r.CreatedAt, e)
		}
		_ = s.Close()
		_ = q.Close()
		v, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		defer v.Close()
		if n, e := v.ReconcileInterruptedRuns(ctx); e != nil || n != 1 {
			t.Fatal(n, e)
		}
		r, e = v.GetCheckRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		var x struct {
			Status           string
			Completed, Total int
			Results          []struct{ NodeID string }
		}
		if e := json.Unmarshal(r.Payload, &x); e != nil || x.Status != "interrupted" || r.Status != "interrupted" || x.Completed != 2 || x.Total != 4 || len(x.Results) != 2 || x.Results[0].NodeID != "A" || x.Results[1].NodeID != "B" {
			t.Fatalf("incorrect recovery: %s %v", r.Payload, e)
		}
	})
	t.Run("SameReplayDistinguishableFromDifferentCandidate", func(t *testing.T) {
		s, q, _ := setup(t)
		if e := codexFixtureUpdate(s, ctx, id, init, 1, a); e != nil {
			t.Fatal(e)
		}
		same := codexFixtureUpdate(s, ctx, id, init, 1, a)
		different := codexFixtureUpdate(s, ctx, id, init, 1, b)
		read(t, q, a)
		if !errors.Is(same, ErrCheckRunAlreadyApplied) || !errors.Is(different, ErrCheckRunConflict) {
			t.Fatalf("same=%v, different=%v; caller cannot identify already-applied", same, different)
		}
	})
	t.Run("TwoCandidatesBasedOnSameReadOneMayAdvance", func(t *testing.T) {
		s, q, _ := setup(t)
		ready := make(chan error, 2)
		first := make(chan struct{})
		after := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			r, e := s.GetCheckRun(ctx, id)
			if e == nil && !bytes.Equal(r.Payload, init) {
				e = errors.New("expected initial row")
			}
			ready <- e
			<-first
			e = codexFixtureUpdate(s, ctx, id, r.Payload, 1, a)
			done <- e
			close(after)
		}()
		second := make(chan error, 1)
		go func() {
			r, e := q.GetCheckRun(ctx, id)
			if e == nil && !bytes.Equal(r.Payload, init) {
				e = errors.New("expected initial row")
			}
			ready <- e
			<-after
			second <- codexFixtureUpdate(q, ctx, id, r.Payload, 2, bc)
		}()
		e1, e2 := <-ready, <-ready
		close(first)
		fst, snd := <-done, <-second
		if e1 != nil || e2 != nil || fst != nil {
			t.Fatal(e1, e2, fst)
		}
		if !errors.Is(snd, ErrCheckRunConflict) {
			r, _ := q.GetCheckRun(ctx, id)
			t.Errorf("same initial read, both writers succeeded; A disappeared from payload: %s", r.Payload)
		}
		read(t, q, a)
	})
	t.Run("EqualCountConcurrency", func(t *testing.T) {
		s, q, _ := setup(t)
		start := make(chan struct{})
		res := make(chan error, 2)
		go func() { <-start; res <- codexFixtureUpdate(s, ctx, id, init, 1, a) }()
		go func() { <-start; res <- codexFixtureUpdate(q, ctx, id, init, 1, b) }()
		close(start)
		e1, e2 := <-res, <-res
		if (e1 == nil) == (e2 == nil) || !(errors.Is(e1, ErrCheckRunConflict) || errors.Is(e2, ErrCheckRunConflict)) {
			t.Fatalf("expected one winner: %v %v", e1, e2)
		}
		r, e := q.GetCheckRun(ctx, id)
		if e != nil || !bytes.Equal(r.Payload, a) && !bytes.Equal(r.Payload, b) {
			t.Fatalf("invalid persisted row %s %v", r.Payload, e)
		}
	})
	t.Run("IdentityAndCountMatchStoredPayload", func(t *testing.T) {
		s, q, _ := setup(t)
		bad := codexFixtureView(t, "other", "running")
		e := codexFixtureUpdate(s, ctx, id, init, 1, bad)
		if e == nil {
			t.Errorf("saved payload for different id and completed count")
		}
		read(t, q, init)
	})
	t.Run("DeferredConstraintRollsBackAtCommit", func(t *testing.T) {
		s, q, _ := setup(t)
		for _, stmt := range []string{"CREATE TABLE review_parent(id INTEGER PRIMARY KEY)", "CREATE TABLE review_child(id INTEGER REFERENCES review_parent(id) DEFERRABLE INITIALLY DEFERRED)", "CREATE TRIGGER review_on_write AFTER UPDATE OF payload ON check_runs BEGIN INSERT INTO review_child VALUES (1); END"} {
			if _, e := s.db.ExecContext(ctx, stmt); e != nil {
				t.Fatal(e)
			}
		}
		e := codexFixtureUpdate(s, ctx, id, init, 1, a)
		if e == nil {
			t.Error("false success on commit failure")
		}
		t.Logf("update error: %v", e)
		read(t, q, init)
		var n int
		if e := q.db.QueryRowContext(ctx, "SELECT count(*) FROM review_child").Scan(&n); e != nil || n != 0 {
			t.Fatalf("rolled-back side effect count: %d, %v", n, e)
		}
	})
	t.Run("TerminalAndMissingNotUpdated", func(t *testing.T) {
		s, q, _ := setup(t)
		if e := codexFixtureUpdate(s, ctx, "unknown", codexFixtureView(t, "unknown", "running"), 1, codexFixtureView(t, "unknown", "running", "A")); !errors.Is(e, ErrNotFound) {
			t.Fatal(e)
		}
		for _, state := range []string{"done", "canceled", "failed", "interrupted"} {
			v := codexFixtureView(t, id, state, "A")
			if e := s.SaveCheckRun(ctx, CheckRun{ID: id, Status: state, Payload: v}); e != nil {
				t.Fatal(e)
			}
			if e := codexFixtureUpdate(s, ctx, id, a, 2, ab); !errors.Is(e, ErrCheckRunConflict) {
				t.Error(state)
			}
			read(t, q, v)
		}
	})

	// Extends the original seven cases. Every failed call must leave the last acknowledged bytes readable.
	t.Run("CommittedNodeSurvivesAdvance", func(t *testing.T) {
		s, q, _ := setup(t)
		if e := codexFixtureUpdate(s, ctx, id, init, 1, a); e != nil {
			t.Fatal(e)
		}
		read(t, q, a)
		base, e := q.GetCheckRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		if e := codexFixtureUpdate(q, ctx, id, base.Payload, 2, bc); e == nil {
			t.Error("accepted replacement omitting previously committed A")
		}
		read(t, s, a)
		if e := codexFixtureUpdate(q, ctx, id, base.Payload, 2, ab); e != nil {
			t.Fatal(e)
		}
		read(t, s, ab)
	})
	t.Run("LegalInputOrderMayInsertBeforePriorNode", func(t *testing.T) {
		s, q, _ := setup(t)
		if e := codexFixtureUpdate(s, ctx, id, init, 1, b); e != nil {
			t.Fatal(e)
		}
		base, e := q.GetCheckRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		if e := codexFixtureUpdate(q, ctx, id, base.Payload, 2, ab); e != nil {
			t.Fatal(e)
		}
		read(t, s, ab)
	})
	for _, sample := range []struct {
		name     string
		payload  []byte
		newCount int
	}{
		{"RejectOtherRunID", codexFixtureView(t, "other", "running", "A"), 1},
		{"RejectDifferentPayloadCompleted", a, 2},
		{"RejectContradictoryPayloadState", codexFixtureView(t, id, "done", "A"), 1},
		{"RejectCountDifferentFromResults", []byte(`{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":4,"results":[{"nodeId":"A"}]}`), 2},
	} {
		t.Run(sample.name, func(t *testing.T) {
			s, q, _ := setup(t)
			if e := codexFixtureUpdate(s, ctx, id, init, sample.newCount, sample.payload); e == nil {
				t.Error("invalid snapshot reported as saved")
			}
			read(t, q, init)
		})
	}
}

// Adapt the delivered expected/candidate API, not database contents. Never refresh expected here.
func codexFixtureUpdate(s *Store, ctx context.Context, id string, prior []byte, candidateCount int, candidate []byte) error {
	switch st := any(s).(type) {
	case interface {
		UpdateCheckRunProgress(context.Context, string, int, int, []byte) error
	}:
		var expected struct {
			Completed int `json:"completed"`
		}
		if err := json.Unmarshal(prior, &expected); err != nil {
			return err
		}
		return st.UpdateCheckRunProgress(ctx, id, expected.Completed, candidateCount, candidate)
	case interface {
		UpdateCheckRunProgress(context.Context, string, []byte, int, []byte) error
	}:
		return st.UpdateCheckRunProgress(ctx, id, prior, candidateCount, candidate)
	default:
		panic("unsupported frozen API: update only this signature adapter after inspecting the receipt")
	}
}
