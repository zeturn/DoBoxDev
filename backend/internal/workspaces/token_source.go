package workspaces

import (
	"context"
	"time"
)

type tokenSource interface {
	token(context.Context, time.Duration) accessToken
	taskRuntime(time.Duration) time.Duration
}

type sessionSource struct {
	auth *Auth
	id   string
}

func (s sessionSource) token(ctx context.Context, need time.Duration) accessToken {
	return s.auth.sessionToken(ctx, s.id, need)
}

func (sessionSource) taskRuntime(configured time.Duration) time.Duration { return configured }

type bearerSource struct{ accessToken }

func (s bearerSource) token(_ context.Context, _ time.Duration) accessToken {
	if !time.Now().Before(s.expires) {
		return accessToken{}
	}
	return s.accessToken
}

const taskTokenMargin = 120 * time.Second

func (s bearerSource) taskRuntime(configured time.Duration) time.Duration {
	return min(configured, (time.Until(s.expires) - taskTokenMargin).Truncate(time.Second))
}
