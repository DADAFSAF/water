package transport

import (
	"net/http"
	"sync"
	"time"
)

type intake struct {
	admitted chan struct{}
	active   chan struct{}
}

func newIntake(clients int) intake {
	return intake{
		admitted: make(chan struct{}, max(1, 64/clients)),
		active:   make(chan struct{}, max(1, 4/clients)),
	}
}

// Hold a slot through submission or synchronous delivery so decoded bodies
// cannot accumulate behind a blocked store, worker or response writer.
func (keys access) limitEvolution(next http.Handler) http.HandlerFunc {
	total := newIntake(1)
	quotas := make(map[string]intake)
	for _, c := range keys {
		if c.Evolution {
			quotas[c.Name] = intake{}
		}
	}
	for name := range quotas {
		quotas[name] = newIntake(len(quotas))
	}
	var projects projectIntakes
	return func(w http.ResponseWriter, r *http.Request) {
		own, ok := quotas[r.PathValue("client")]
		if grant, dynamic := r.Context().Value(gatewayKey{}).(gatewayGrant); dynamic && grant.client.Evolution {
			slots, release := projects.acquire(grant.client.Scope)
			defer release()
			own, ok = slots, true
		}
		if !ok {
			fail(w, r, "forbidden", http.StatusForbidden)
			return
		}
		for _, slots := range []chan struct{}{own.admitted, total.admitted} {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				fail(w, r, "evolution intake busy", http.StatusTooManyRequests)
				return
			}
		}
		// Wait locally first. A slow client must not reserve global workers
		// for requests that are still waiting on its own quota.
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for _, slots := range []chan struct{}{own.active, total.active} {
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
				fail(w, r, "evolution intake busy", http.StatusTooManyRequests)
				return
			case slots <- struct{}{}:
				defer func() { <-slots }()
			}
		}
		if r.Context().Err() == nil {
			next.ServeHTTP(w, r)
		}
	}
}

// Keep only active projects. One project may occupy at most half the global slots.
type projectIntakes struct {
	mu   sync.Mutex
	live map[string]*projectIntake
}
type projectIntake struct {
	intake
	users int
}

func (p *projectIntakes) acquire(scope string) (intake, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.live == nil {
		p.live = make(map[string]*projectIntake)
	}
	v := p.live[scope]
	if v == nil {
		v = &projectIntake{intake: newIntake(2)}
		p.live[scope] = v
	}
	v.users++
	return v.intake, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		v.users--
		if v.users == 0 {
			delete(p.live, scope)
		}
	}
}
