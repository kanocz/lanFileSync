package watch

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/fsnotify/fsevents"
)

// Watch signals on the returned channel whenever something changes
// under root, until ctx ends.
//
// FSEvents takes one stream for the whole tree. kqueue would hold a
// descriptor per file, which a photo folder exhausts.
func Watch(ctx context.Context, root string) (<-chan struct{}, error) {
	if fi, err := os.Stat(root); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	es := &fsevents.EventStream{
		Paths:   []string{root},
		Latency: 200 * time.Millisecond,
		Flags:   fsevents.FileEvents | fsevents.NoDefer,
	}
	if err := es.Start(); err != nil {
		return nil, err
	}
	out := make(chan struct{}, 1)
	go func() {
		defer es.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case batch := <-es.Events:
				for _, e := range batch {
					if !internal(e.Path) {
						notify(out)
						break
					}
				}
			}
		}
	}()
	return out, nil
}
