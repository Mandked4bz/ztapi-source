package qximage

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
)

// Test-only port. There is no channel registration, SQL or network client.
// Snapshot includes only the adjudication, never the image or the URL.
type trialSnapshot struct {
	Attempt        Failure
	State          string
	Loss           Loss
	Credit, Charge int64
	LedgerRows     int
}
type trialStore struct {
	mu        sync.Mutex
	rows      map[string]trialSnapshot
	claimed   map[string]string
	interrupt bool
}

func newTrial() *trialStore {
	return &trialStore{rows: map[string]trialSnapshot{}, claimed: map[string]string{}}
}

func (s *trialStore) admit(f Failure) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.RequestID == "" || s.claimed[f.RequestID] != "" || s.rows[f.Operation].State != "" {
		return ErrConflict
	}
	s.claimed[f.RequestID] = f.Operation
	s.rows[f.Operation] = trialSnapshot{Attempt: f, State: "writing"}
	return nil
}

func (s *trialStore) Transaction(op string, run func(ReleaseTx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[op]
	if !ok || s.claimed[r.Attempt.RequestID] != op {
		return ErrConflict
	}
	if err := run(&r); err != nil {
		return err
	}
	// Inject failure after both staged mutations but before commit.
	if s.interrupt {
		return ErrConflict
	}
	s.rows[op] = r
	return nil
}
func (r *trialSnapshot) LockedFailedHold() (Failure, error) {
	if r.State != "not_delivered" {
		return Failure{}, ErrConflict
	}
	return r.Attempt, nil
}
func (r *trialSnapshot) Previous() (Loss, bool, error) { return r.Loss, r.State == "released", nil }
func (r *trialSnapshot) ReleaseAndRecord(l Loss) error {
	r.Credit += l.Reserved
	r.LedgerRows++
	r.Loss = l
	r.State = "released"
	return nil
}
func (r *trialSnapshot) RecordLateCost(l Loss) error { r.Loss = l; return nil }

func (s *trialStore) finish(f Failure, cost *int64) error {
	s.mu.Lock()
	r := s.rows[f.Operation]
	if r.Attempt != f {
		s.mu.Unlock()
		return ErrConflict
	}
	switch r.State {
	case "delivered":
		r.State = "settled"
		r.Charge = f.Reserved
		r.LedgerRows++
		s.rows[f.Operation] = r
		s.mu.Unlock()
		return nil
	case "settled":
		s.mu.Unlock()
		return nil
	case "not_delivered", "released":
		s.mu.Unlock()
		return ReleaseFailed(s, f, cost)
	default:
		s.mu.Unlock()
		return ErrConflict
	}
}

// f is the trusted pre-bound attempt. A missing proof of delivery is not
// affirmative proof of non-delivery: an interrupted writer stays unresolved.
func trialForward(s *trialStore, f Failure, c Contract, resp *http.Response, out io.Writer, cost *int64) error {
	defer resp.Body.Close()
	ids := resp.Header.Values(common.RequestIdKey)
	if resp.StatusCode != http.StatusOK || len(ids) != 1 || ids[0] != f.RequestID || c.Model != f.Model || s.admit(f) != nil {
		return ErrConflict
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxNanoWire+1))
	result := Payload{}
	if err == nil {
		result, err = deliverNano(context.Background(), c, raw, func(context.Context, string, Contract) (Payload, error) {
			// Inject a failed fetch with no DNS/HTTP.
			return Payload{}, errDelivery
		})
	}
	if err == nil {
		var body []byte
		body, err = common.Marshal(map[string][]Payload{"data": {result}})
		if err == nil {
			var n int
			n, err = out.Write(body)
			if n != len(body) {
				err = io.ErrShortWrite
			}
		}
	}
	s.mu.Lock()
	r := s.rows[f.Operation]
	r.State = "not_delivered"
	if err == nil {
		r.State = "delivered"
	}
	s.rows[f.Operation] = r
	s.mu.Unlock()
	return s.finish(f, cost)
}

type shortSink struct{}

func (shortSink) Write(data []byte) (int, error) { return len(data) / 2, nil }

func TestS89R1Gateway(t *testing.T) {
	f := Failure{"op", "hold", "fixture-id", "nano-banana-pro", 40000}
	c := Contract{f.Model, "", "image/png", 64, 32}
	encoded := base64.StdEncoding.EncodeToString(nanoBytes(t, c))
	good := nanoPart(c.MIME, encoded, true)
	paid := int64(100000)
	response := func(part string) *http.Response {
		rr := httptest.NewRecorder()
		rr.Header().Set(common.RequestIdKey, f.RequestID)
		rr.Write(nanoWire(c.Model, part))
		return rr.Result()
	}
	for _, tt := range []struct {
		name, part  string
		short, pass bool
	}{
		{"inline", good, false, true}, {"empty", "", false, false}, {"fetch", nanoPart(c.MIME, "", false), false, false},
		{"corrupt", nanoPart(c.MIME, "eA==", true), false, false}, {"short", good, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTrial()
			out := new(bytes.Buffer)
			var sink io.Writer = out
			if tt.short {
				sink = shortSink{}
			}
			if err := trialForward(s, f, c, response(tt.part), sink, &paid); err != nil {
				t.Fatal(err)
			}
			r := s.rows[f.Operation]
			if tt.pass {
				if r.State != "settled" || r.Credit != 0 || r.Charge != f.Reserved || !strings.Contains(out.String(), encoded) || strings.Contains(out.String(), host) || ReleaseFailed(s, f, &paid) == nil {
					t.Fatal("delivery")
				}
			} else if r.State != "released" || r.Credit != f.Reserved || r.Charge != 0 || r.Loss.Kind != "upstream_billed_undelivered" || r.Loss.SupplierQuota != paid || out.Len() != 0 {
				t.Fatal("loss misclassified")
			}
			if s.finish(f, &paid) != nil || r != s.rows[f.Operation] || r.LedgerRows != 1 || s.admit(f) == nil {
				t.Fatal("duplicate")
			}
			another := f
			another.Operation = "other"
			if s.admit(another) == nil {
				t.Fatal("cross-operation id reuse")
			}
		})
	}
	t.Run("identity", func(t *testing.T) {
		for _, ids := range [][]string{nil, {"other"}, {f.RequestID, f.RequestID}} {
			resp := response(good)
			resp.Header[common.RequestIdKey] = ids
			s := newTrial()
			if trialForward(s, f, c, resp, io.Discard, &paid) == nil || len(s.rows) != 0 {
				t.Fatal("ambiguous id")
			}
		}
	})
	t.Run("uncertain-delivery", func(t *testing.T) {
		s := newTrial()
		if s.admit(f) != nil || s.finish(f, &paid) == nil || s.rows[f.Operation].LedgerRows != 0 {
			t.Fatal("blind refund or charge")
		}
	})
	t.Run("rollback-restore-late-evidence", func(t *testing.T) {
		s := newTrial()
		s.interrupt = true
		if trialForward(s, f, c, response(""), io.Discard, nil) == nil {
			t.Fatal("missing rollback")
		}
		r := s.rows[f.Operation]
		if r.LedgerRows != 0 || r.Credit != 0 || r.Loss.Kind != "" || r.State != "not_delivered" {
			t.Fatal("partial commit")
		}
		// Serialize only the synthetic state and rebuild a fresh process model.
		snapshot, err := common.Marshal(s.rows)
		if err != nil {
			t.Fatal(err)
		}
		restored := newTrial()
		if common.Unmarshal(snapshot, &restored.rows) != nil {
			t.Fatal("restore")
		}
		for op, row := range restored.rows {
			restored.claimed[row.Attempt.RequestID] = op
		}
		if restored.finish(f, nil) != nil || restored.rows[f.Operation].Loss.Kind != "upstream_delivery_failed_unconfirmed" {
			t.Fatal("no proof")
		}
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if restored.finish(f, &paid) != nil {
					t.Error("late proof")
				}
			}()
		}
		wg.Wait()
		final := restored.rows[f.Operation]
		if final.LedgerRows != 1 || final.Charge != 0 || final.Credit != 40000 || final.Loss.SupplierQuota != paid || !Pause(1, 1) {
			t.Fatal("recovery")
		}
	})
}
