// Command messages-standby is the bridge's desktop form (docs/DESKTOP.md): WhatsApp and Signal as linked devices on
// this computer, which ConTacts desktop starts beside itself and speaks to over standard input and output.
//
//	messages-standby --data <folder>
//
// Exit codes: 0 when standard input closes, 2 for bad arguments, 3 when another helper holds the folder, 1 otherwise.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"cz.teous/messages-bridge/networks/standby"
)

func main() { os.Exit(run()) }

func run() int {
	log.SetOutput(os.Stderr)
	log.SetPrefix("messages-standby: ")
	data := flag.String("data", "", "the helper's folder: its store and each network's keys")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(standby.Version)
		return 0
	}
	if *data == "" || flag.NArg() > 0 {
		flag.Usage()
		return 2
	}
	if err := os.MkdirAll(*data, 0o700); err != nil {
		log.Printf("data folder: %v", err)
		return 1
	}
	unlock, err := standby.Lock(filepath.Join(*data, "standby.lock"))
	if errors.Is(err, standby.ErrLocked) {
		log.Print(err)
		return 3
	}
	if err != nil {
		log.Printf("lock: %v", err)
		return 1
	}
	defer unlock()

	store, err := standby.OpenStore(filepath.Join(*data, "standby.db"))
	if err != nil {
		log.Printf("store: %v", err)
		return 1
	}
	defer store.Close()
	srv := standby.NewServer(os.Stdout)
	hub, err := standby.NewHub(*data, store, networks, srv.Emit, time.Now)
	if err != nil {
		log.Printf("networks: %v", err)
		return 1
	}
	defer hub.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go hub.Run(ctx)
	log.Printf("%s ready", standby.Version)
	if err := srv.Serve(os.Stdin, hub); err != nil {
		log.Printf("stdin: %v", err)
	}
	return 0
}
