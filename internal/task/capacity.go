package task

// Compute usage from the bounded live index under Runner.mu. This keeps the
// accounting consistent across cancellation, timeout, expiry and late returns.
type usage struct {
	entries, pending, bytes int
}

func (u *usage) add(e *entry, reserve int) {
	u.entries++
	if e.state == Queued || e.state == Running {
		u.pending++
		u.bytes += reserve
	} else {
		u.bytes += len(e.payload)
	}
}

// Reserve room for the largest allowed response before accepting work.
// A small completed response gives the unused reservation back immediately.
func (u usage) fits(l Limits, clients int) bool {
	budget := max(l.PayloadBytes, l.Pending*l.PayloadBytes/clients)
	return u.entries < max(1, l.Entries/clients) && u.pending < max(1, l.Pending/clients) &&
		u.bytes <= budget-l.PayloadBytes
}

func (r *Runner) fits(client string) bool {
	var total, own usage
	for _, e := range r.byID {
		if r.expire(e) {
			continue
		}
		total.add(e, r.limits.PayloadBytes)
		if r.quotaKey(e) == client {
			own.add(e, r.limits.PayloadBytes)
		}
	}
	return total.fits(r.limits, 1) && own.fits(r.limits, max(1, r.limits.Clients))
}

// Do not let a blocked tenant at the head prevent another tenant from running.
// A cancelled worker counts until execute returns, even if its receipt expired.
func (r *Runner) nextEligible() *entry {
	slots := max(1, r.limits.Workers/max(1, r.limits.Clients))
	for node := r.queue.Front(); node != nil; node = node.Next() {
		e := node.Value.(*entry)
		if r.working[r.quotaKey(e)] < slots {
			return e
		}
	}
	return nil
}

func (r *Runner) quotaKey(e *entry) string {
	if r.limits.ByProject {
		return e.key.scope
	}
	return e.key.client
}
