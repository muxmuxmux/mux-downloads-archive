package localmx

import "context"

type olderHistoryKey struct{}

// WithOlderHistory marks an explicit backward page as quiet even at a timestamp tie.
func WithOlderHistory(ctx context.Context) context.Context {
	return context.WithValue(ctx, olderHistoryKey{}, true)
}
