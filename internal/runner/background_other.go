//go:build !linux

package runner

func (a *Admitter) BackgroundWait() string { return "" }
