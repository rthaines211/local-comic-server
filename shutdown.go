package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// How long a stop may take. The Mac app kills a server that isn't gone after
// 3 seconds, and Docker after 10.
const (
	answersLeft = 700 * time.Millisecond  // for answers on their way
	savesLeft   = 1500 * time.Millisecond // for what is being saved
)

// appGone asks for a stop because the Mac app that started this is no more.
var appGone = make(chan struct{}, 1)

// serve answers requests until the server is told to stop, and then finishes
// what it is saving. It returns an error only when it can't serve at all.
func serve(h *http.Server, l net.Listener, db *store.Store) error {
	told := make(chan os.Signal, 2)
	signal.Notify(told, os.Interrupt, syscall.SIGTERM)

	// Streams that stay open for as long as an app does (/events) end with it.
	open, end := context.WithCancel(context.Background())
	h.BaseContext = func(net.Listener) context.Context { return open }

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-told:
		case <-appGone:
			select {
			case <-told: // it said so before it went
			default:
				appCrashed.Store(true)
			}
		}
		log.Print("stopping")
		go func() {
			<-told // asked again: now
			os.Exit(1)
		}()
		end()
		ctx, cancel := context.WithTimeout(context.Background(), answersLeft)
		defer cancel()
		if h.Shutdown(ctx) != nil {
			h.Close()
		}
		// A scan or a worker that is still busy now finds the library closed. It
		// is as with a stop by force: what it was doing goes on at the next start.
		out := log.New(log.Writer(), "", log.LstdFlags)
		log.SetOutput(io.Discard)
		if err := db.Finish(savesLeft); err != nil {
			out.Printf("stopped; the last changes are in the -wal file beside the library: %v", err)
			return
		}
		out.Print("stopped, the library is saved")
	}()
	if err := h.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-stopped
	return nil
}
