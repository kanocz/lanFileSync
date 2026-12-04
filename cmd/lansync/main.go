// Command lansync syncs folders between a LAN server and its clients.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/netcond"
	"github.com/kanocz/lanFileSync/internal/server"
	"github.com/kanocz/lanFileSync/internal/watch"
)

const usage = `usage:
  lansync keygen
  lansync server -c <config> [-init]
  lansync client -c <config> [-once | -check | -ui]
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen()
	case "server":
		err = runServer(ctx, log, os.Args[2:])
	case "client":
		err = runClient(ctx, log, os.Args[2:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "lansync:", err)
		os.Exit(1)
	}
}

func keygen() error {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(k))
	return nil
}

func runServer(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	path := fs.String("c", "", "config file")
	init := fs.Bool("init", false, "mark the configured folders as sync roots, then exit")
	fs.Parse(args)
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if err := cfg.ValidateServer(); err != nil {
		return err
	}
	if *init {
		return server.Init(cfg)
	}
	srv, err := server.New(cfg, log)
	if err != nil {
		return err
	}
	return srv.Run(ctx, watch.Watch)
}

func runClient(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("client", flag.ExitOnError)
	path := fs.String("c", "", "config file")
	once := fs.Bool("once", false, "sync every folder once, then exit")
	check := fs.Bool("check", false, "print the network state and the server the rules select, then exit")
	ui := fs.Bool("ui", false, "run under the menu bar app: commands on stdin, events on stdout")
	fs.Parse(args)
	if *ui && (*once || *check) {
		return errors.New("-ui cannot be combined with -once or -check")
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if err := cfg.ValidateClient(); err != nil {
		return err
	}
	if *check {
		return netCheck(cfg)
	}
	if *ui {
		return runUI(ctx, cfg, log, os.Stdin, os.Stdout)
	}
	c, err := client.New(cfg, log, notify)
	if err != nil {
		return err
	}
	if *once {
		addr := netcond.Pick(cfg.Servers, netcond.Probe())
		if addr == "" {
			log.Info("no matching network; nothing was contacted")
			return nil
		}
		return syncOnce(ctx, c, cfg, addr)
	}
	netEvents, err := netcond.Events(ctx)
	if err != nil {
		return fmt.Errorf("network change events: %w", err)
	}
	return c.Run(ctx, client.RunDeps{Probe: netcond.Probe, NetEvents: netEvents, Watch: watch.Watch})
}

// notify shows a conflict on the desktop where notify-send exists
// (Linux). Sync errors are already in the log.
func notify(e client.Event) {
	if e.Kind != "conflict" {
		return
	}
	if bin, err := exec.LookPath("notify-send"); err == nil {
		exec.Command(bin, "lansync: conflict", e.Folder+"/"+e.Path).Start()
	}
}

// netCheck shows what the network rules see, for working out why the
// client does or does not sync.
func netCheck(cfg *config.Config) error {
	s := netcond.Probe()
	fmt.Printf("wifi: %q\n", s.SSID)
	for _, i := range s.Ifaces {
		kind := "lan"
		if i.PointToPoint {
			kind = "tunnel"
		}
		fmt.Printf("%-10s %-6s %v\n", i.Name, kind, i.Addrs)
	}
	if addr := netcond.Pick(cfg.Servers, s); addr != "" {
		fmt.Println("server:", addr)
	} else {
		fmt.Println("server: none, no rule matches this network")
	}
	return nil
}

// syncOnce runs one pass over every folder and reports the first error
// after trying them all.
func syncOnce(ctx context.Context, c *client.Client, cfg *config.Config, addr string) error {
	var first error
	for _, f := range cfg.Folders {
		if _, err := c.SyncFolder(ctx, addr, f); err != nil {
			slog.Error("sync failed", "err", err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}
