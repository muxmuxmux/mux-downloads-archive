package exports

import (
	"context"
	"io"
)

type progressKey struct{}

// WithProgress attaches a callback that archive transfers call whenever bytes arrive.
func WithProgress(ctx context.Context, progress func()) context.Context {
	return context.WithValue(ctx, progressKey{}, progress)
}

func reportProgress(ctx context.Context) {
	if progress, _ := ctx.Value(progressKey{}).(func()); progress != nil {
		progress()
	}
}

type progressReader struct {
	ctx context.Context
	r   io.Reader
}

func (p progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		reportProgress(p.ctx)
	}
	return n, err
}
