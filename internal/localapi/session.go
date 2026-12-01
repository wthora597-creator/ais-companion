package localapi

import (
	"context"
	"sync"
	"time"
)

const fixtureSessionLifetime = 24 * time.Hour

// fixtureSession receives the validity of the local test account from the
// platform owner after it has opened its vault. HTTP callers cannot update it.
type fixtureSession struct {
	mu      sync.Mutex
	expires time.Time
	ctx     context.Context
	cancel  context.CancelFunc
}

// SetFixtureSession sets an expiry in Unix milliseconds. Zero revokes the
// session and cancels any requests still using it.
func (s *Service) SetFixtureSession(expiresAtMillis int64) {
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	now := time.Now()
	expires := time.UnixMilli(expiresAtMillis)
	if !expires.After(now) || expires.After(now.Add(fixtureSessionLifetime)) {
		expires = time.Time{}
	}
	if s.session.expires.Equal(expires) || s.lifetime.Err() != nil {
		return
	}
	if s.session.cancel != nil {
		s.session.cancel()
	}
	s.session.expires = expires
	s.session.ctx, s.session.cancel = nil, nil
	if !expires.IsZero() {
		s.session.ctx, s.session.cancel = context.WithDeadline(s.lifetime, expires)
	}
}

func (s *Service) fixtureSessionContext() context.Context {
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	if s.session.ctx == nil || s.session.ctx.Err() != nil || !s.session.expires.After(time.Now()) {
		return nil
	}
	return s.session.ctx
}
