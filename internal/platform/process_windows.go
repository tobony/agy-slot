//go:build windows

package platform

import "context"

// PSInspector is a stub on Windows: process inspection is not implemented, so
// a switch cannot detect a running desktop app or terminal agy session there.
type PSInspector struct{}

func (PSInspector) List(ctx context.Context) ([]Proc, error) { return nil, nil }
