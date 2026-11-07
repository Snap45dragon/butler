// Package call keeps the state of the door's one call and decides who holds
// it. The first person to answer wins; the door's audio and video then go to
// that person's browser only, and only their microphone reaches the door.
package call

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sailesh/butler/internal/door"
)

// Door is what the manager needs from the door station; *door.Door
// implements it.
type Door interface {
	Answer(ctx context.Context, callID string) error
	Hangup(ctx context.Context, callID string) error
	SendAudio(frame []byte) error
}

// Peer is one browser's media connection; *bridge.Session implements it.
type Peer interface {
	WriteStationAudio(pkt []byte) error
	WriteStationVideo(pkt []byte) error
}

// Status is where the call is.
type Status string

const (
	Idle     Status = "idle"
	Ringing  Status = "ringing"
	Answered Status = "answered"
)

// Outcome sums up a finished call.
type Outcome string

const (
	OutcomeMissed   Outcome = "missed"   // nobody talked to the visitor
	OutcomeAnswered Outcome = "answered" // someone did
)

// State is what every page shows. It is sent to browsers as JSON.
type State struct {
	Status     Status    `json:"status"`
	CallID     string    `json:"callId,omitempty"`
	Button     int       `json:"button,omitempty"`
	Since      time.Time `json:"since"`
	AnsweredBy string    `json:"answeredBy,omitempty"` // the client holding the call
	Last       *LastCall `json:"last,omitempty"`       // the previous call, for "missed call" notices
}

// LastCall describes the most recent finished call.
type LastCall struct {
	Button     int       `json:"button"`
	Outcome    Outcome   `json:"outcome"`
	AnsweredBy string    `json:"answeredBy,omitempty"`
	Reason     string    `json:"reason"` // the door's end reason, for the log and debugging
	Ended      time.Time `json:"ended"`
}

var (
	ErrNoCall          = errors.New("no call is ringing")
	ErrAlreadyAnswered = errors.New("the call was already answered")
	ErrNotYours        = errors.New("the call is held by someone else")
)

// Manager holds the call state. Create it with New, then SetDoor. It
// implements door.Handler.
type Manager struct {
	log  *slog.Logger
	door Door

	mu        sync.Mutex
	state     State
	answering bool // an Answer is waiting for the door
	holder    string
	peer      Peer // the holder's media connection; set while answering too
	subs      map[chan State]struct{}
	mediaErr  string // last media error logged, so a broken path logs once
}

// New returns a manager with no call. log may be nil.
func New(log *slog.Logger) *Manager {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Manager{log: log, state: State{Status: Idle, Since: time.Now()}, subs: map[chan State]struct{}{}}
}

// SetDoor connects the manager to the door. The door and the manager each
// need the other, so this is separate from New; call it before the door runs.
func (m *Manager) SetDoor(d Door) { m.door = d }

// State returns the current state.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Subscribe returns a channel that receives the current state and then every
// change. A slow reader only misses intermediate states, never the latest.
// Call stop when done; it closes the channel.
func (m *Manager) Subscribe() (updates <-chan State, stop func()) {
	ch := make(chan State, 1)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	ch <- m.state
	m.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			m.mu.Lock()
			delete(m.subs, ch)
			close(ch)
			m.mu.Unlock()
		})
	}
}

// publishLocked sends the state to every subscriber, replacing any update
// they haven't read yet. Callers hold m.mu, so sends never race.
func (m *Manager) publishLocked() {
	for ch := range m.subs {
		select {
		case <-ch:
		default:
		}
		ch <- m.state
	}
}

// DoorEvent implements door.Handler.
func (m *Manager) DoorEvent(ev door.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev.Kind {
	case door.Ringing:
		m.state = State{Status: Ringing, CallID: ev.CallID, Button: ev.Button, Since: time.Now(), Last: m.state.Last}
		m.log.Info("ringing", "button", ev.Button)
	case door.Ended:
		if ev.CallID != m.state.CallID {
			return // a call we never saw ring
		}
		last := &LastCall{Button: ev.Button, Outcome: OutcomeMissed, Reason: string(ev.Reason), Ended: time.Now()}
		if m.state.Status == Answered {
			last.Outcome, last.AnsweredBy = OutcomeAnswered, m.state.AnsweredBy
		}
		m.state = State{Status: Idle, Since: time.Now(), Last: last}
		m.holder, m.peer = "", nil
		m.log.Info("call ended", "button", ev.Button, "outcome", last.Outcome, "reason", ev.Reason)
	}
	m.publishLocked()
}

// DoorAudio implements door.Handler: the door's audio goes to the holder.
func (m *Manager) DoorAudio(pkt []byte) {
	if p := m.currentPeer(); p != nil {
		m.noteMediaErr(p.WriteStationAudio(pkt))
	}
}

// DoorVideo implements door.Handler: the door's video goes to the holder.
func (m *Manager) DoorVideo(pkt []byte) {
	if p := m.currentPeer(); p != nil {
		m.noteMediaErr(p.WriteStationVideo(pkt))
	}
}

func (m *Manager) currentPeer() Peer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peer
}

// Answer gives the ringing call to client, whose browser media is peer.
// Exactly one of several simultaneous calls succeeds; the others get
// ErrAlreadyAnswered.
func (m *Manager) Answer(ctx context.Context, client string, peer Peer) error {
	m.mu.Lock()
	switch {
	case m.state.Status == Answered || m.answering:
		m.mu.Unlock()
		return ErrAlreadyAnswered
	case m.state.Status != Ringing:
		m.mu.Unlock()
		return ErrNoCall
	}
	callID := m.state.CallID
	// The peer is set before the door answers: the door's media starts as
	// soon as it has our 200 OK.
	m.answering, m.holder, m.peer = true, client, peer
	m.mu.Unlock()

	// Not under the lock: it waits for the door. Not cancelled with the
	// caller's request either: if a phone drops its HTTP request mid-answer,
	// the door may already be answered, and we must know the real outcome.
	doorCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	err := m.door.Answer(doorCtx, callID)
	cancel()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.answering = false
	if err != nil {
		if m.holder == client {
			m.holder, m.peer = "", nil
		}
		switch {
		case errors.Is(err, door.ErrNoCall):
			return ErrNoCall // the visitor gave up just as we answered
		case errors.Is(err, door.ErrNotRinging):
			return ErrAlreadyAnswered
		}
		return fmt.Errorf("answer at the door: %w", err)
	}
	if m.state.CallID != callID || m.state.Status != Ringing {
		return ErrNoCall // the visitor gave up while we were answering
	}
	m.state.Status, m.state.AnsweredBy, m.state.Since = Answered, client, time.Now()
	m.log.Info("answered", "button", m.state.Button, "by", client)
	m.publishLocked()
	return nil
}

// Hangup ends the call held by client.
func (m *Manager) Hangup(ctx context.Context, client string) error {
	m.mu.Lock()
	if m.state.Status != Answered {
		m.mu.Unlock()
		return ErrNoCall
	}
	if m.holder != client {
		m.mu.Unlock()
		return ErrNotYours
	}
	callID := m.state.CallID
	m.mu.Unlock()
	// The door reports the end as an event, which updates the state.
	doorCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := m.door.Hangup(doorCtx, callID)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, door.ErrNoCall), errors.Is(err, door.ErrNotAnswered):
		return ErrNoCall // the call ended at the door meanwhile
	}
	return fmt.Errorf("hang up at the door: %w", err)
}

// Talk sends one 40 ms PCMU frame from client's microphone to the door if
// client holds the call; otherwise it is dropped.
func (m *Manager) Talk(client string, frame []byte) {
	m.mu.Lock()
	holds := m.state.Status == Answered && m.holder == client
	m.mu.Unlock()
	if holds {
		m.noteMediaErr(m.door.SendAudio(frame))
	}
}

// PeerGone is called when client's browser connection has gone. If client
// held the call, it is hung up rather than leaving the visitor talking to
// nobody until the door's 300 s limit.
func (m *Manager) PeerGone(client string) {
	m.mu.Lock()
	holds := m.state.Status == Answered && m.holder == client
	m.mu.Unlock()
	if !holds {
		return
	}
	m.log.Warn("the person talking disconnected; hanging up", "client", client)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Hangup(ctx, client); err != nil {
		m.log.Error("hang-up after disconnect failed", "err", err)
	}
}

// noteMediaErr logs a media error the first time it happens, and forgets it
// after a success, so a recurring fault is logged again.
func (m *Manager) noteMediaErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		m.mediaErr = ""
		return
	}
	if m.mediaErr != err.Error() {
		m.mediaErr = err.Error()
		m.log.Error("media relay failed", "err", err)
	}
}

// The manager receives the door's events and media.
var _ door.Handler = (*Manager)(nil)
