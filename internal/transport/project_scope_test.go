package transport

import (
	"context"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/source/infra"
)

func TestInterfaceClassificationPinnedAcrossBranches(t *testing.T) {
	var mcp atomic.Bool
	var reads atomic.Int32
	d := Directory{ProjectLookup: func(context.Context, string) (infra.Registration, error) {
		reads.Add(1)
		return infra.Registration{Exists: true, Classified: true, MCP: mcp.Load()}, nil
	}}
	request := func() context.Context { return d.withProject(httptest.NewRequest("POST", "/", nil)).Context() }
	old := request()
	if ok, err := d.projectIdentity(old, "P"); !ok || err != nil {
		t.Fatal(err)
	}
	mcp.Store(true)
	next := request()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Go(func() {
			for _, ctx := range []context.Context{old, next} {
				if ok, err := d.projectIdentity(ctx, "P"); !ok || err != nil {
					t.Error(err)
				}
				if (interfaceGate(ctx, "P", "http") != nil) != (ctx == next) {
					t.Error("request rebound")
				}
				for _, adapter := range []string{"postgres", "elasticsearch"} {
					if err := interfaceGate(ctx, "P", adapter); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	wg.Wait()
	if reads.Load() != 2 {
		t.Fatal(reads.Load())
	}
	if _, err := d.projectIdentity(old, "Q"); err == nil {
		t.Fatal("cross-project reuse")
	}
}

func TestProjectLookupStopsOnInterruption(t *testing.T) {
	for _, early := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		d := Directory{ProjectLookup: func(context.Context, string) (infra.Registration, error) {
			calls++
			cancel()
			return infra.Registration{Exists: true, Classified: true}, nil
		}}
		if early {
			cancel()
		}
		r := d.withProject(httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		out := httptest.NewRecorder()
		if d.requireProject(r.Context(), out, r, "P") || out.Code != 503 || early && calls != 0 || !early && calls != 1 {
			t.Fatalf("early=%t calls=%d status=%d", early, calls, out.Code)
		}
	}
}
