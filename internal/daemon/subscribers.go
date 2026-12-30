package daemon

import (
	"context"
	"encoding/json"
	"net"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) handleSubscribe(ctx context.Context, conn net.Conn) {
	ch := d.addSubscriber()
	defer d.removeSubscriber(ch)

	snap := d.Snapshot()
	if err := writeEvent(conn, ipc.Event{Type: "snapshot", Snapshot: &snap}); err != nil {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeEvent(conn, ev); err != nil {
				return
			}
		}
	}
}

func (d *Daemon) addSubscriber() chan ipc.Event {
	ch := make(chan ipc.Event, 32)
	d.mu.Lock()
	if d.closedSubs {
		close(ch)
	} else {
		d.subscribers[ch] = struct{}{}
	}
	d.mu.Unlock()
	return ch
}

func (d *Daemon) removeSubscriber(ch chan ipc.Event) {
	d.mu.Lock()
	if _, ok := d.subscribers[ch]; ok {
		delete(d.subscribers, ch)
		close(ch)
	}
	d.mu.Unlock()
}

func (d *Daemon) closeAllSubscribers() {
	d.mu.Lock()
	d.closedSubs = true
	for ch := range d.subscribers {
		delete(d.subscribers, ch)
		close(ch)
	}
	d.mu.Unlock()
}

func (d *Daemon) broadcastEvent(eventType string, run *model.Run) {
	d.mu.RLock()
	hasSubs := len(d.subscribers) > 0
	d.mu.RUnlock()
	if !hasSubs {
		return
	}

	snap := d.Snapshot()
	var runCopy *model.Run
	if run != nil {
		c := d.shown(*run)
		runCopy = &c
	}
	ev := ipc.Event{
		Type:     eventType,
		Snapshot: &snap,
		Run:      runCopy,
	}

	d.mu.RLock()
	for ch := range d.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	d.mu.RUnlock()
}

func okResponse(v any) ipc.Response {
	data, err := json.Marshal(v)
	if err != nil {
		return ipc.Response{OK: false, Error: err.Error()}
	}
	return ipc.Response{OK: true, Data: data}
}

func errResponse(err error) ipc.Response {
	return ipc.Response{OK: false, Error: err.Error()}
}

func writeResponse(conn net.Conn, resp ipc.Response) {
	writeResponseWithin(conn, resp, 5*time.Second)
}

func writeResponseWithin(conn net.Conn, resp ipc.Response, limit time.Duration) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(limit))
	_, _ = conn.Write(data)
}

func writeEvent(conn net.Conn, ev ipc.Event) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Write(data)
	return err
}
