package call

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sailesh/butler/internal/door"
)

// fakeDoor records what the manager asks of the door.
type fakeDoor struct {
	mu        sync.Mutex
	honourCtx bool // fail Answer if its context is done, like the real door would
	answerErr error
	answered  []string
	hungUp    []string
	sent      [][]byte
}

func (f *fakeDoor) Answer(ctx context.Context, id string) error {
	time.Sleep(5 * time.Millisecond) // the real door takes ~20 ms; widens any race
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.honourCtx && ctx.Err() != nil {
		return ctx.Err()
	}
	f.answered = append(f.answered, id)
	return f.answerErr
}

func (f *fakeDoor) Hangup(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hungUp = append(f.hungUp, id)
	return nil
}

func (f *fakeDoor) SendAudio(frame []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, frame)
	return nil
}

// fakePeer is a browser's media connection.
type fakePeer struct {
	mu           sync.Mutex
	audio, video int
}

func (p *fakePeer) WriteStationAudio([]byte) error { p.mu.Lock(); p.audio++; p.mu.Unlock(); return nil }
func (p *fakePeer) WriteStationVideo([]byte) error { p.mu.Lock(); p.video++; p.mu.Unlock(); return nil }
func (p *fakePeer) counts() (int, int)             { p.mu.Lock(); defer p.mu.Unlock(); return p.audio, p.video }

func newManager() (*Manager, *fakeDoor) {
	fd := &fakeDoor{}
	m := New(nil)
	m.SetDoor(fd)
	return m, fd
}

func ring(m *Manager, id string, button int) {
	m.DoorEvent(door.Event{Kind: door.Ringing, CallID: id, Button: button})
}

func TestRingAnswerTalkHangUp(t *testing.T) {
	ctx := context.Background()
	m, fd := newManager()
	alice, bob := &fakePeer{}, &fakePeer{}

	ring(m, "c1", 2)
	if s := m.State(); s.Status != Ringing || s.Button != 2 || s.CallID != "c1" {
		t.Fatalf("state %+v, want ringing on button 2", s)
	}

	if err := m.Answer(ctx, "alice", alice); err != nil {
		t.Fatalf("alice answers: %v", err)
	}
	if err := m.Answer(ctx, "bob", bob); !errors.Is(err, ErrAlreadyAnswered) {
		t.Errorf("bob answers after alice: %v, want ErrAlreadyAnswered", err)
	}
	if s := m.State(); s.Status != Answered || s.AnsweredBy != "alice" {
		t.Fatalf("state %+v, want answered by alice", s)
	}

	// Door media goes to the person who answered, and only to them.
	m.DoorAudio([]byte{1})
	m.DoorVideo([]byte{2})
	if a, v := alice.counts(); a != 1 || v != 1 {
		t.Errorf("alice got %d audio, %d video; want 1, 1", a, v)
	}
	if a, v := bob.counts(); a != 0 || v != 0 {
		t.Errorf("bob got media he should not: %d audio, %d video", a, v)
	}

	// Only the person talking reaches the door.
	m.Talk("bob", []byte("bob"))
	m.Talk("alice", []byte("alice"))
	if len(fd.sent) != 1 || string(fd.sent[0]) != "alice" {
		t.Errorf("door got %q, want only alice's frame", fd.sent)
	}

	if err := m.Hangup(ctx, "bob"); !errors.Is(err, ErrNotYours) {
		t.Errorf("bob hangs up: %v, want ErrNotYours", err)
	}
	if err := m.Hangup(ctx, "alice"); err != nil {
		t.Fatalf("alice hangs up: %v", err)
	}
	if len(fd.hungUp) != 1 || fd.hungUp[0] != "c1" {
		t.Errorf("door hang-ups %v, want [c1]", fd.hungUp)
	}

	m.DoorEvent(door.Event{Kind: door.Ended, CallID: "c1", Button: 2, Reason: door.EndHangup})
	s := m.State()
	if s.Status != Idle || s.Last == nil || s.Last.Outcome != OutcomeAnswered || s.Last.AnsweredBy != "alice" {
		t.Fatalf("state %+v (last %+v), want idle after an answered call", s, s.Last)
	}
	m.DoorAudio([]byte{1})
	if a, _ := alice.counts(); a != 1 {
		t.Error("media still relayed after the call ended")
	}
}

func TestOnlyOneOfManyAnswers(t *testing.T) {
	m, _ := newManager()
	ring(m, "c1", 1)

	const people = 20
	var wins, lost int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range people {
		wg.Go(func() {
			err := m.Answer(context.Background(), string(rune('a'+i)), &fakePeer{})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				wins++
			case errors.Is(err, ErrAlreadyAnswered):
				lost++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	if wins != 1 || lost != people-1 {
		t.Fatalf("%d answered and %d lost, want exactly one winner", wins, lost)
	}
}

func TestEndings(t *testing.T) {
	tests := []struct {
		name   string
		answer bool
		reason door.EndReason
		want   Outcome
	}{
		{name: "visitor gives up", reason: door.EndCancelled, want: OutcomeMissed},
		{name: "nobody answered in time", reason: door.EndTimeout, want: OutcomeMissed},
		{name: "door hangs up a conversation", answer: true, reason: door.EndDoorHangup, want: OutcomeAnswered},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newManager()
			ring(m, "c1", 3)
			if tt.answer {
				if err := m.Answer(context.Background(), "alice", &fakePeer{}); err != nil {
					t.Fatal(err)
				}
			}
			m.DoorEvent(door.Event{Kind: door.Ended, CallID: "c1", Button: 3, Reason: tt.reason})
			s := m.State()
			if s.Status != Idle || s.Last == nil || s.Last.Outcome != tt.want || s.Last.Button != 3 {
				t.Fatalf("state %+v (last %+v), want idle with outcome %q", s, s.Last, tt.want)
			}
		})
	}
}

func TestFailedAnswerFreesTheCall(t *testing.T) {
	m, fd := newManager()
	fd.answerErr = errors.New("door said no")
	ring(m, "c1", 1)
	if err := m.Answer(context.Background(), "alice", &fakePeer{}); err == nil {
		t.Fatal("answer should fail")
	}
	if s := m.State(); s.Status != Ringing {
		t.Errorf("state %+v, want still ringing (the door decides when it ends)", s)
	}
	fd.answerErr = nil
	if err := m.Answer(context.Background(), "bob", &fakePeer{}); err != nil {
		t.Errorf("bob could not answer after alice's attempt failed: %v", err)
	}
}

// A phone that drops its HTTP request mid-answer (sleep, Wi-Fi roaming)
// must not leave the door answered while the manager thinks it is ringing.
func TestAnswerSurvivesACancelledRequest(t *testing.T) {
	m, fd := newManager()
	fd.honourCtx = true
	ring(m, "c1", 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Answer(ctx, "alice", &fakePeer{}); err != nil {
		t.Fatalf("Answer with a cancelled request: %v", err)
	}
	if s := m.State(); s.Status != Answered || s.AnsweredBy != "alice" {
		t.Errorf("state %+v, want answered by alice", s)
	}
}

func TestDoorErrorsMapToCallErrors(t *testing.T) {
	tests := []struct {
		name    string
		doorErr error
		want    error
	}{
		{name: "call ended at the door", doorErr: door.ErrNoCall, want: ErrNoCall},
		{name: "already answered at the door", doorErr: door.ErrNotRinging, want: ErrAlreadyAnswered},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, fd := newManager()
			fd.answerErr = tt.doorErr
			ring(m, "c1", 1)
			if err := m.Answer(context.Background(), "alice", &fakePeer{}); !errors.Is(err, tt.want) {
				t.Errorf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestAnswerWithNoCall(t *testing.T) {
	m, _ := newManager()
	if err := m.Answer(context.Background(), "alice", &fakePeer{}); !errors.Is(err, ErrNoCall) {
		t.Errorf("got %v, want ErrNoCall", err)
	}
}

// A conversation must not be left open at the door when the browser holding
// it goes away (tab closed, phone lost Wi-Fi).
func TestPeerGoneHangsUp(t *testing.T) {
	m, fd := newManager()
	ring(m, "c1", 1)
	if err := m.Answer(context.Background(), "alice", &fakePeer{}); err != nil {
		t.Fatal(err)
	}
	m.PeerGone("bob")
	if len(fd.hungUp) != 0 {
		t.Fatal("hung up when someone else left")
	}
	m.PeerGone("alice")
	if len(fd.hungUp) != 1 {
		t.Fatal("did not hang up when the person talking left")
	}
}

func TestSubscribersSeeTheLatestState(t *testing.T) {
	m, _ := newManager()
	updates, stop := m.Subscribe()
	defer stop()
	if s := <-updates; s.Status != Idle {
		t.Fatalf("first update %+v, want the current (idle) state", s)
	}
	ring(m, "c1", 4)
	select {
	case s := <-updates:
		if s.Status != Ringing || s.Button != 4 {
			t.Fatalf("update %+v, want ringing on button 4", s)
		}
	case <-time.After(time.Second):
		t.Fatal("no update after a ring")
	}
	stop()
	ring(m, "c2", 1) // must not block or panic after unsubscribing
}
