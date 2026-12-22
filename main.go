// zen-tunnel connects services in your own network (a database on a laptop or an office server)
// to Zenera agents. It only connects out, over HTTPS; nothing needs to accept connections.
//
//	zen-tunnel login --server https://tunnel.example.com zct_...   save a service's token
//	zen-tunnel run                                                connect every saved service
//	zen-tunnel list | logout <name> | version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zenera-ai/zen-tunnel/internal/config"
	"github.com/zenera-ai/zen-tunnel/internal/tunnel"
)

// version is set at release time (-ldflags "-X main.version=...").
var version = "dev"

const usage = `zen-tunnel connects services in your network to Zenera agents (outbound HTTPS only).

Usage:
  zen-tunnel login [--server URL] [--only host:port] TOKEN   check and save a service's token
  zen-tunnel run                                             connect all saved services
  zen-tunnel list                                            show saved services
  zen-tunnel logout NAME|TOKEN-PREFIX                        forget a service
  zen-tunnel version

The token and server come from Zenera: Network → Private services → your service → Set up
connector. Proxies: HTTPS_PROXY and NO_PROXY are honored. Config: %s
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "zen-tunnel:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	path, _ := config.Path()
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Printf(usage, path)
		return nil
	}
	switch args[0] {
	case "version", "--version":
		fmt.Println("zen-tunnel", version)
		return nil
	case "login":
		return login(args[1:])
	case "run":
		return runAll()
	case "list":
		return list()
	case "logout":
		if len(args) != 2 {
			return errors.New("usage: zen-tunnel logout NAME|TOKEN-PREFIX")
		}
		f, err := config.Load()
		if err != nil {
			return err
		}
		n := f.Remove(args[1])
		if n == 0 {
			return fmt.Errorf("no saved service matches %q (see zen-tunnel list)", args[1])
		}
		if err := config.Save(f); err != nil {
			return err
		}
		fmt.Printf("Removed %d service(s). Restart zen-tunnel run for it to take effect.\n", n)
		return nil
	}
	return fmt.Errorf("unknown command %q; see zen-tunnel help", args[0])
}

func login(args []string) error {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	server := flags.String("server", "", "the tunnel server, e.g. https://tunnel.example.com")
	only := flags.String("only", "", "the one host:port this connector may dial (optional)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: zen-tunnel login [--server URL] [--only host:port] TOKEN")
	}
	token := strings.TrimSpace(flags.Arg(0))
	if !strings.HasPrefix(token, "zct_") {
		return errors.New("that is not a connector token (they start with zct_)")
	}
	if *server == "" {
		return errors.New("--server is required: use the URL shown next to your token in Zenera")
	}
	svc := tunnel.Service{Server: *server, Token: token, Only: *only}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hello, err := tunnel.New(version).Check(ctx, svc)
	if err != nil {
		return fmt.Errorf("checking the token with %s: %w", *server, err)
	}
	f, err := config.Load()
	if err != nil {
		return err
	}
	f.Put(config.Service{Server: *server, Token: token, Name: hello.Service, Target: hello.Target.String(), Only: *only})
	if err := config.Save(f); err != nil {
		return err
	}
	fmt.Printf("Saved %q: agents will reach %s from this machine.\n", hello.Service, hello.Target)
	if tunnel.Unsafe(hello.Target.Host) {
		fmt.Println("Warning: that address is cloud metadata or link-local; zen-tunnel will refuse it.")
	}
	fmt.Println("Start it with: zen-tunnel run   (or: brew services start zen-tunnel)")
	return nil
}

func list() error {
	f, err := config.Load()
	if err != nil {
		return err
	}
	if len(f.Services) == 0 {
		fmt.Println("No services yet: zen-tunnel login --server URL TOKEN")
		return nil
	}
	for _, s := range f.Services {
		only := ""
		if s.Only != "" {
			only = " (only " + s.Only + ")"
		}
		fmt.Printf("%-24s → %-22s %s  %s…%s\n", s.Name, s.Target, s.Server, s.Token[:min(8, len(s.Token))], only)
	}
	return nil
}

func runAll() error {
	f, err := config.Load()
	if err != nil {
		return err
	}
	if len(f.Services) == 0 {
		return errors.New("no services yet: zen-tunnel login --server URL TOKEN")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := tunnel.New(version)
	client.Logger.Printf("zen-tunnel %s: connecting %d service(s)", version, len(f.Services))
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for _, s := range f.Services {
		wg.Add(1)
		go func(s config.Service) {
			defer wg.Done()
			err := client.Run(ctx, tunnel.Service{Server: s.Server, Token: s.Token, Only: s.Only})
			if err != nil {
				client.Logger.Printf("%s: stopped: %v", s.Name, err)
				mu.Lock()
				failed++
				mu.Unlock()
			}
		}(s)
	}
	wg.Wait()
	if failed == len(f.Services) && ctx.Err() == nil {
		return errors.New("every service stopped; fix the errors above and run again")
	}
	return nil
}
