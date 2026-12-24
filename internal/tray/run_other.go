//go:build !linux || android

package tray

import (
	"context"
	"errors"

	"github.com/kanocz/lanFileSync/internal/client"
)

// Run is only there for Linux; macOS has its own menu bar app.
func Run(context.Context, string, func(client.Event)) error {
	return errors.New("the tray icon is for Linux; on macOS use the menu bar app")
}
