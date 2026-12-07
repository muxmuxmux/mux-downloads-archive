//go:build !darwin

package netwatch

// Watch is unsupported here; Android reports network changes from the app.
func Watch(onChange func()) (*Watcher, error) { return nil, ErrUnsupported }
