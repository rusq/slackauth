//go:build !darwin

package desktop

import "context"

func cookie(context.Context, ...Option) (string, error) {
	return "", ErrUnsupportedOS
}
