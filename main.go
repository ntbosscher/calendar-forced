// calendar-forced — an in-your-face meeting alarm for macOS.
//
// Polls your Apple Calendar (via the native cf-helper EventKit binary) and, for
// each upcoming meeting, escalates:
//
//	T-5 min : amber overlay + a single alert sound (auto-dismisses).
//	T-0     : red full-screen takeover + an alert sound that repeats until you
//	          dismiss it with a keypress. On dismissal it opens the meeting link.
//
// The overlay is drawn by cf-helper at the screen-saver window level, so it shows
// over full-screen apps and is not suppressed by Focus / Do Not Disturb.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Event struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	AllDay   bool   `json:"allDay"`
	Calendar string `json:"calendar"`
	Location string `json:"location"`
	Notes    string `json:"notes"`
}

func (e Event) StartTime() time.Time { return time.Unix(e.Start, 0) }

var meetingURLRe = regexp.MustCompile(`https?://[^\s<>"]*(?:zoom\.us|meet\.google\.com|teams\.microsoft\.com|teams\.live\.com|webex\.com|whereby\.com|meet\.jit\.si)[^\s<>"]*`)

// MeetingURL returns the first video-call link found in the event, if any.
func (e Event) MeetingURL() string {
	for _, field := range []string{e.Location, e.Notes} {
		if m := meetingURLRe.FindString(field); m != "" {
			return strings.TrimRight(m, ".,);")
		}
	}
	return ""
}

type stage int

const (
	stageWarn stage = iota // T-5
	stageNow               // T-0
)

type config struct {
	helperPath   string
	warnLead     time.Duration // fire the amber warning this long before start
	pollInterval time.Duration
	lookahead    time.Duration
	missGrace    time.Duration // don't fire T-0 if the meeting already started longer ago than this
	sound        string        // system sound name or path; "" disables audio
	repeatEvery  time.Duration // gap between repeated alert sounds at T-0
	skipCalRe    *regexp.Regexp
}

type daemon struct {
	cfg   config
	fired map[string]bool // key: eventID|stage
	mu    sync.Mutex
}

func main() {
	exeDir := ""
	if p, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(p)
	}

	var (
		helper    = flag.String("helper", "", "path to cf-helper (default: alongside this binary, else ./bin/cf-helper)")
		warnMin   = flag.Int("warn", 5, "minutes before start for the pre-warning")
		pollSec   = flag.Int("poll", 30, "calendar poll interval, seconds")
		sound     = flag.String("sound", "Sosumi", "system sound name (see /System/Library/Sounds) or file path; empty disables audio")
		repeatSec = flag.Int("repeat", 4, "seconds between repeated alert sounds at meeting start")
		skipCal   = flag.String("skip-calendars", "", "regex of calendar names to ignore")
		testAlert = flag.String("test-alert", "", "show a test alert (warn|urgent) and exit")
	)
	flag.Parse()

	helperPath := resolveHelper(*helper, exeDir)

	if *testAlert != "" {
		cfg := config{helperPath: helperPath, sound: *sound, repeatEvery: time.Duration(*repeatSec) * time.Second}
		d := &daemon{cfg: cfg, fired: map[string]bool{}}
		ev := Event{Title: "Test Meeting", Calendar: "Test", Start: time.Now().Unix()}
		if *testAlert == "warn" {
			d.fire(context.Background(), ev, stageWarn)
		} else {
			d.fire(context.Background(), ev, stageNow)
		}
		return
	}

	var skipRe *regexp.Regexp
	if *skipCal != "" {
		skipRe = regexp.MustCompile(*skipCal)
	}

	cfg := config{
		helperPath:   helperPath,
		warnLead:     time.Duration(*warnMin) * time.Minute,
		pollInterval: time.Duration(*pollSec) * time.Second,
		lookahead:    2 * time.Hour,
		missGrace:    90 * time.Second,
		sound:        *sound,
		repeatEvery:  time.Duration(*repeatSec) * time.Second,
		skipCalRe:    skipRe,
	}

	d := &daemon{cfg: cfg, fired: map[string]bool{}}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("calendar-forced started (helper=%s, warn=%dm, poll=%ds)", helperPath, *warnMin, *pollSec)
	d.loop(ctx)
	log.Printf("calendar-forced stopped")
}

func resolveHelper(flagVal, exeDir string) string {
	candidates := []string{flagVal}
	if exeDir != "" {
		candidates = append(candidates, filepath.Join(exeDir, "cf-helper"))
	}
	candidates = append(candidates, "./bin/cf-helper", "bin/cf-helper")
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			abs, _ := filepath.Abs(c)
			return abs
		}
	}
	log.Fatalf("cf-helper not found; build it with `make` or pass -helper")
	return ""
}

func (d *daemon) loop(ctx context.Context) {
	d.tick(ctx)
	t := time.NewTicker(d.cfg.pollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.tick(ctx)
		}
	}
}

func (d *daemon) tick(ctx context.Context) {
	events, err := d.fetchEvents(ctx)
	if err != nil {
		log.Printf("fetch events: %v", err)
		return
	}

	now := time.Now()
	for _, ev := range events {
		if ev.AllDay {
			continue
		}
		if d.cfg.skipCalRe != nil && d.cfg.skipCalRe.MatchString(ev.Calendar) {
			continue
		}
		untilStart := ev.StartTime().Sub(now)

		// Pre-warning window: within warnLead of start, still upcoming.
		if untilStart > 0 && untilStart <= d.cfg.warnLead && !d.hasFired(ev.ID, stageWarn) {
			d.markFired(ev.ID, stageWarn)
			go d.fire(ctx, ev, stageWarn)
		}

		// Start window: at/just past start, but not so long ago we missed it.
		if untilStart <= 0 && untilStart > -d.cfg.missGrace && !d.hasFired(ev.ID, stageNow) {
			d.markFired(ev.ID, stageWarn) // no point warning about a meeting that already started
			d.markFired(ev.ID, stageNow)
			go d.fire(ctx, ev, stageNow)
		}
	}
}

func (d *daemon) fetchEvents(ctx context.Context) ([]Event, error) {
	mins := fmt.Sprintf("%d", int(d.cfg.lookahead.Minutes()))
	cmd := exec.CommandContext(ctx, d.cfg.helperPath, "events", mins)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var events []Event
	if err := json.Unmarshal(out, &events); err != nil {
		return nil, fmt.Errorf("parse events: %w (%s)", err, truncate(string(out), 200))
	}
	return events, nil
}

// fire runs one alert. For stageNow it repeats the alert sound until the
// overlay is dismissed, then opens the meeting link.
func (d *daemon) fire(ctx context.Context, ev Event, st stage) {
	wakeDisplay()

	when := ev.StartTime().Format("3:04 PM")
	if st == stageWarn {
		go d.playSound(ctx)
		subtitle := fmt.Sprintf("at %s   ·   %s", when, ev.Calendar)
		// Amber warning auto-dismisses after 20s.
		d.runOverlay(ctx, ev.Title, subtitle, "warn", 20)
		return
	}

	// stageNow: repeat the alert sound until the (blocking) overlay is dismissed.
	overlayDone := make(chan int32, 1)
	subtitle := fmt.Sprintf("started at %s   ·   %s", when, ev.Calendar)
	if url := ev.MeetingURL(); url != "" {
		subtitle = fmt.Sprintf("%s   ·   %s", subtitle, hostOf(url))
	}

	go func() {
		overlayDone <- d.runOverlay(ctx, ev.Title, subtitle, "urgent", 180)
	}()

	repeat := d.cfg.repeatEvery
	if repeat <= 0 {
		repeat = 4 * time.Second
	}
	soundCtx, cancelSound := context.WithCancel(ctx)
	go func() {
		for {
			d.playSound(soundCtx)
			select {
			case <-soundCtx.Done():
				return
			case <-time.After(repeat):
			}
		}
	}()

	code := <-overlayDone
	cancelSound()

	// If the user actively dismissed (code 0) and there's a link, drop them in.
	if code == 0 {
		if url := ev.MeetingURL(); url != "" {
			log.Printf("opening meeting link: %s", url)
			_ = exec.Command("open", url).Run()
		}
	}
}

func (d *daemon) runOverlay(ctx context.Context, title, subtitle, level string, timeoutSec int) int32 {
	args := []string{"alert", "--title", title, "--subtitle", subtitle, "--level", level,
		"--timeout", fmt.Sprintf("%d", timeoutSec)}
	cmd := exec.CommandContext(ctx, d.cfg.helperPath, args...)
	err := cmd.Run()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return int32(ee.ExitCode())
	}
	log.Printf("overlay error: %v", err)
	return -1
}

func (d *daemon) playSound(ctx context.Context) {
	if d.cfg.sound == "" {
		return // audio disabled
	}
	path := d.cfg.sound
	if !strings.ContainsRune(path, '/') {
		path = fmt.Sprintf("/System/Library/Sounds/%s.aiff", path)
	}
	_ = exec.CommandContext(ctx, "afplay", path).Run()
}

func wakeDisplay() {
	// Nudge the display awake so the overlay is actually visible.
	_ = exec.Command("caffeinate", "-u", "-t", "2").Start()
}

func (d *daemon) hasFired(id string, st stage) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.fired[key(id, st)]
}

func (d *daemon) markFired(id string, st stage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fired[key(id, st)] = true
}

func key(id string, st stage) string { return fmt.Sprintf("%s|%d", id, st) }

func hostOf(u string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
