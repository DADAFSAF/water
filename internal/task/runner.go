package task

import (
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Limits bound workers, unfinished tasks, total entries and encoded payloads.
// Pending defaults to Entries. Clients counts authorized evolution clients;
// zero uses a single shared quota. Pending * PayloadBytes is the payload budget.
type Limits struct {
	ByProject                                        bool // Share a project quota across all verified callers.
	Workers, Pending, Entries, PayloadBytes, Clients int
	Retention                                        time.Duration
}

// Grant identifies the task owner and the exact authorization to recheck.
type Grant struct {
	Standalone                                         bool
	Client, Scope, Publication, Dataset, BindingDigest string
}

// Authorize must check current access; a run ID never confers access.
type Authorize func(context.Context, Grant) error

// Status represents an in-memory task's state.
type Status string

// Terminal states cannot be overwritten by late completions.
const (
	Queued    Status = "queued"
	Running   Status = "running"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	Cancelled Status = "cancelled"
	TimedOut  Status = "timed_out"
)

// Admission and access failures are separate from computation problems.
var (
	ErrUnavailable = errors.New("run unavailable")
	ErrKeyConflict = errors.New("request key already used for different input")
	ErrCapacity    = errors.New("run capacity reached")
	ErrRequest     = errors.New("invalid run request")
)

// Snapshot is a caller-owned copy. Only a successful run carries a result.
type Snapshot struct {
	State   Status
	Result  *Result
	Problem *Problem
}

type requestKey struct{ client, scope, key string }
type entry struct {
	id          string
	key         requestKey
	grant       Grant
	fingerprint [32]byte
	ctx         context.Context
	cancel      context.CancelFunc
	queued      *list.Element
	state       Status
	expires     time.Time
	cleanup     *time.Timer
	payload     []byte
	history     *History
}

// Runner schedules the oldest eligible entry, preserving FIFO per client.
type Runner struct {
	mu      sync.Mutex
	limits  Limits
	engine  Engine
	allow   Authorize
	queue   list.List
	active  int
	working map[string]int
	byKey   map[requestKey]*entry
	byID    map[string]*entry
	closed  bool
	workers sync.WaitGroup
}

// NewRunner requires explicit capacity, retention and authorization policies.
func NewRunner(l Limits, allow Authorize, engine Engine) (*Runner, error) {
	if l.Pending == 0 {
		l.Pending = l.Entries
	}
	if l.Clients < 0 || l.Pending > l.Entries || l.Pending < l.Workers || l.Workers < 1 || l.PayloadBytes < 1 || l.Retention <= 0 || allow == nil || engine == nil {
		return nil, ErrRequest
	}
	if l.Pending > math.MaxInt/l.PayloadBytes {
		return nil, ErrRequest
	}
	return &Runner{working: make(map[string]int), limits: l, allow: allow, engine: engine, byKey: make(map[requestKey]*entry), byID: make(map[string]*entry)}, nil
}

// Submit accepts a resolved definition. The caller context ends at admission.
func (r *Runner) Submit(ctx context.Context, client, key string, src Source, in Request) (string, error) {
	e, err := prepareEntry(client, key, src, in, r.limits.PayloadBytes)
	if err != nil {
		return "", err
	}
	if err := r.allow(ctx, e.grant); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil || r.closed {
		return "", ErrUnavailable
	}
	if prior := r.byKey[e.key]; prior != nil && !r.expire(prior) {
		if prior.fingerprint != e.fingerprint {
			return "", ErrKeyConflict
		}
		return prior.id, nil
	}
	return r.admit(e)
}

func (r *Runner) admit(e *entry) (string, error) {
	if !r.fits(r.quotaKey(e)) {
		return "", ErrCapacity
	}
	e.id = rand.Text()
	e.ctx, e.cancel = context.WithTimeout(context.Background(), 5*time.Minute)
	e.queued = r.queue.PushBack(e)
	r.byID[e.id], r.byKey[e.key] = e, e
	context.AfterFunc(e.ctx, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.interrupt(e)
	})
	r.dispatch()
	return e.id, nil
}

func (r *Runner) dispatch() {
	for !r.closed && r.active < r.limits.Workers && r.queue.Len() > 0 {
		e := r.nextEligible()
		if e == nil {
			return
		}
		if r.interrupt(e) {
			continue
		}
		r.queue.Remove(e.queued)
		e.queued = nil
		e.state = Running
		r.active++
		r.working[r.quotaKey(e)]++
		r.workers.Add(1)
		data, h := e.payload, e.history
		e.payload, e.history = nil, nil
		go r.execute(e, data, h)
	}
}

func (r *Runner) execute(e *entry, data []byte, h *History) {
	defer r.workers.Done()
	state, payload := r.encode(e, data, h)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.interrupt(e) {
		r.finish(e, state, payload)
	}
	r.active--
	r.working[r.quotaKey(e)]--
	if r.working[r.quotaKey(e)] == 0 {
		delete(r.working, r.quotaKey(e))
	}
	r.dispatch()
}

// interrupt also checks the deadline synchronously if the timer is waiting for mu.
func (r *Runner) interrupt(e *entry) bool {
	if e.state != Running && e.state != Queued {
		return true
	}
	deadline, _ := e.ctx.Deadline()
	if !time.Now().Before(deadline) {
		r.finish(e, TimedOut, nil)
		return true
	}
	if r.closed || e.ctx.Err() != nil {
		r.finish(e, Cancelled, nil)
		return true
	}
	return false
}

func (r *Runner) finish(e *entry, state Status, payload []byte) {
	if e.queued != nil {
		r.queue.Remove(e.queued)
		e.queued = nil
	}
	e.cancel()
	e.history = nil
	e.state, e.payload = state, payload
	if r.closed {
		return
	}
	e.expires = time.Now().Add(r.limits.Retention)
	e.cleanup = time.AfterFunc(r.limits.Retention, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.expire(e)
	})
}

func (r *Runner) expire(e *entry) bool {
	if e.expires.IsZero() || time.Now().Before(e.expires) {
		return false
	}
	if r.byID[e.id] == e {
		e.cleanup.Stop()
		delete(r.byID, e.id)
		delete(r.byKey, e.key)
		e.payload = nil
	}
	return true
}

// Lookup rechecks authorization without holding the queue lock or re-running Yi.
func (r *Runner) Lookup(ctx context.Context, client, scope, id string) (Snapshot, error) {
	return r.access(ctx, client, scope, id, false)
}

// Cancel is idempotent. A running worker releases its slot only on actual exit.
func (r *Runner) Cancel(ctx context.Context, client, scope, id string) (Snapshot, error) {
	return r.access(ctx, client, scope, id, true)
}

func (r *Runner) access(ctx context.Context, client, scope, id string, cancel bool) (Snapshot, error) {
	r.mu.Lock()
	e := r.byID[id]
	r.mu.Unlock()
	if e == nil || e.key.client != client || e.key.scope != scope {
		return Snapshot{}, ErrUnavailable
	}
	if err := r.allow(ctx, e.grant); err != nil {
		return Snapshot{}, err
	}
	r.mu.Lock()
	if ctx.Err() != nil || r.closed || r.byID[id] != e || r.expire(e) {
		r.mu.Unlock()
		return Snapshot{}, ErrUnavailable
	}
	if !r.interrupt(e) && cancel {
		r.finish(e, Cancelled, nil)
	}
	state, payload := e.state, e.payload
	r.mu.Unlock()
	out := Snapshot{State: state}
	if state == Failed && payload == nil {
		out.Problem = &Problem{Code: "result_too_large"}
	}
	if state == Failed || state == Succeeded {
		if payload != nil && json.Unmarshal(payload, &out) != nil {
			return Snapshot{}, ErrUnavailable
		}
	}
	return out, nil
}

// Close refuses new submissions and waits for all outstanding work to exit.
func (r *Runner) Close() {
	r.mu.Lock()
	r.closed = true
	for _, e := range r.byID {
		r.interrupt(e)
		if e.cleanup != nil {
			e.cleanup.Stop()
		}
		e.payload = nil
	}
	clear(r.byID)
	clear(r.byKey)
	r.mu.Unlock()
	r.workers.Wait()
}

type inputSnapshot struct {
	Grant      Grant
	Definition semantic.Definition
	Input      Request
}

func prepareEntry(client, key string, src Source, in Request, limit int) (*entry, error) {
	_, valid := validateRequest(src, in)
	if !valid || client == "" || len(key) == 0 || len(key) > 256 {
		return nil, ErrRequest
	}
	if src.Standalone && src.History == nil {
		return nil, ErrRequest
	}
	g := Grant{Client: client, Scope: src.Scope, Publication: src.Publication, Standalone: src.Standalone}
	ownerScope := src.Scope
	if src.Standalone {
		ownerScope = ""
	}
	e := &entry{key: requestKey{client, ownerScope, key}, state: Queued}
	if h := src.History; h != nil {
		if h.Scope != src.Scope || h.Client != client || h.Publication != src.Publication || src.Publication == "" || (h.Read == nil && h.ReadSnapshot == nil) || h.Dataset == "" || h.BindingDigest == "" {
			return nil, ErrRequest
		}
		copied := *h
		e.history = &copied
		g.Dataset, g.BindingDigest = h.Dataset, h.BindingDigest
	}
	data, err := json.Marshal(inputSnapshot{g, src.Definition, in})
	if err != nil || len(data) > limit {
		return nil, ErrRequest
	}
	e.payload, e.fingerprint, e.grant = data, sha256.Sum256(data), g
	return e, nil
}

func (r *Runner) compute(e *entry, data []byte, h *History) Snapshot {
	var snap inputSnapshot
	if json.Unmarshal(data, &snap) != nil {
		return Snapshot{State: Failed, Problem: &Problem{Code: "invalid_input"}}
	}
	if err := r.allow(e.ctx, e.grant); err != nil {
		code := "run_access_unavailable"
		if errors.Is(err, ErrUnavailable) {
			code = "access_denied"
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = "run_access_timeout"
		}
		return Snapshot{State: Failed, Problem: &Problem{Code: code}}
	}
	src := Source{Scope: e.grant.Scope, Publication: e.grant.Publication, Definition: snap.Definition, History: h}
	out, problem := Run(e.ctx, src, snap.Input, r.engine)
	if problem != nil {
		return Snapshot{State: Failed, Problem: problem}
	}
	return Snapshot{State: Succeeded, Result: &out}
}

// Encode outside the queue lock. A worker panic is isolated from other runs.
func (r *Runner) encode(e *entry, data []byte, h *History) (state Status, payload []byte) {
	defer func() {
		if recover() != nil {
			state = Failed
			payload, _ = json.Marshal(Snapshot{State: Failed, Problem: &Problem{Code: "internal"}})
			if len(payload) > r.limits.PayloadBytes {
				payload = nil
			}
		}
	}()
	out := r.compute(e, data, h)
	if e.ctx.Err() != nil {
		return Cancelled, nil
	}
	payload, err := json.Marshal(out)
	if err != nil || len(payload) > r.limits.PayloadBytes {
		return Failed, nil
	}
	return out.State, payload
}
