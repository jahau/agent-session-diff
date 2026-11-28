package render

import (
	"fmt"
	"sort"
	"time"

	"github.com/jahau/agent-session-diff/internal/compare"
	"github.com/jahau/agent-session-diff/internal/model"
)

// Timeline event kinds, in the order they are listed when two events share a
// position.
const (
	KindFile    = "file"
	KindCommand = "command"
	KindTest    = "test"
)

// TimelineEvent is one recorded file change, command or test run, placed on
// its session's lane. Every value comes from the (already redacted) session;
// nothing is inferred.
type TimelineEvent struct {
	Lane      string // "A" or "B"
	Kind      string // KindFile, KindCommand or KindTest
	KindLabel string
	Seq       int
	// Recorded is the recorded timestamp (UTC, second precision), or
	// compare.NotRecorded.
	Recorded string
	// Offset is Recorded relative to the session's first timestamped record,
	// e.g. "+00:01:05"; empty when no timestamp was recorded.
	Offset string
	// TimeNote says what the timestamp marks for commands: "call" or
	// "completion".
	TimeNote string
	Text     string
	Detail   string
	// Status is the recorded status, used for styling ("failed" is
	// highlighted). Empty for test runs without a recorded outcome.
	Status string

	at    time.Duration
	order int
	rank  int
}

// Timeline is the chronological view of both sessions.
type Timeline struct {
	// Timed lists events with a recorded timestamp, ordered by offset from
	// their session's first timestamped record.
	Timed []TimelineEvent
	// Untimed lists, per session, events without a recorded timestamp in
	// recorded order.
	Untimed [2][]TimelineEvent
	Start   [2]string
	Counts  [2]TimelineCounts
}

// TimelineCounts summarises one lane.
type TimelineCounts struct {
	Files, Commands, Tests, WithoutTimestamp int
}

// HasUntimed reports whether either session has events without timestamps.
func (t *Timeline) HasUntimed() bool { return len(t.Untimed[0])+len(t.Untimed[1]) > 0 }

// All returns every event in display order: timed events first, then the
// untimed ones of A and of B.
func (t *Timeline) All() []TimelineEvent {
	out := append([]TimelineEvent{}, t.Timed...)
	out = append(out, t.Untimed[0]...)
	return append(out, t.Untimed[1]...)
}

// BuildTimeline places the recorded events of both sessions on two lanes.
// Positions use recorded timestamps only; events without one are listed
// separately and labelled. Durations and outcomes are never derived: the
// detail text shows recorded values, and "no result recorded" where the
// export has none.
func BuildTimeline(a, b *model.Session) *Timeline {
	t := &Timeline{}
	for i, s := range []*model.Session{a, b} {
		lane := [2]string{"A", "B"}[i]
		t.Start[i] = compare.FormatTime(s.FirstTime)
		for _, ev := range sessionEvents(s, lane) {
			c := &t.Counts[i]
			switch ev.Kind {
			case KindFile:
				c.Files++
			case KindCommand:
				c.Commands++
			case KindTest:
				c.Tests++
			}
			if ev.Offset == "" {
				c.WithoutTimestamp++
				t.Untimed[i] = append(t.Untimed[i], ev)
			} else {
				t.Timed = append(t.Timed, ev)
			}
		}
		sort.SliceStable(t.Untimed[i], func(x, y int) bool { return less(t.Untimed[i][x], t.Untimed[i][y], false) })
	}
	sort.SliceStable(t.Timed, func(x, y int) bool { return less(t.Timed[x], t.Timed[y], true) })
	return t
}

func less(x, y TimelineEvent, byTime bool) bool {
	if byTime && x.at != y.at {
		return x.at < y.at
	}
	if x.Lane != y.Lane {
		return x.Lane < y.Lane
	}
	if x.order != y.order {
		return x.order < y.order
	}
	if x.rank != y.rank {
		return x.rank < y.rank
	}
	return x.Seq < y.Seq
}

func sessionEvents(s *model.Session, lane string) []TimelineEvent {
	var out []TimelineEvent
	place := func(ev *TimelineEvent, ts *time.Time) {
		ev.Recorded = compare.FormatTime(ts)
		if ts != nil && s.FirstTime != nil {
			ev.at = ts.Sub(*s.FirstTime).Truncate(time.Second)
			ev.Offset = formatOffset(ev.at)
		} else {
			ev.TimeNote = "" // nothing recorded, so nothing to qualify
		}
	}
	for _, f := range s.FileChanges {
		ev := TimelineEvent{Lane: lane, Kind: KindFile, KindLabel: "File change", Seq: f.Seq, Text: f.Path, Status: string(f.Status), order: f.Order, rank: 0}
		ev.Detail = fileDetail(f)
		place(&ev, f.Timestamp)
		out = append(out, ev)
	}
	orderOf := map[int]int{}
	for _, c := range s.Commands {
		orderOf[c.Seq] = c.Order
		ev := TimelineEvent{Lane: lane, Kind: KindCommand, KindLabel: "Command", Seq: c.Seq, Text: c.Text, Status: string(c.Status), TimeNote: c.TimestampKind, order: c.Order, rank: 1}
		ev.Detail = commandDetail(c)
		place(&ev, c.Timestamp)
		out = append(out, ev)
	}
	for _, tr := range s.Tests {
		ev := TimelineEvent{Lane: lane, Kind: KindTest, KindLabel: "Test run", Seq: tr.CommandSeq, Text: tr.Command, Status: string(tr.Outcome), order: orderOf[tr.CommandSeq], rank: 2}
		ev.Detail = testDetail(tr)
		place(&ev, tr.Timestamp)
		out = append(out, ev)
	}
	return out
}

func statusText(s model.Status) string {
	if s == model.StatusUnknown || s == "" {
		return "no result recorded"
	}
	return string(s)
}

func fileDetail(f model.FileChange) string {
	d := string(f.Op)
	if f.NewPath != "" {
		d += " → " + f.NewPath
	}
	d += " · " + statusText(f.Status)
	if f.Added != nil || f.Removed != nil {
		d += " · " + lineCounts(f.Added, f.Removed)
	}
	return d
}

func lineCounts(added, removed *int) string {
	v := func(p *int) string {
		if p == nil {
			return "?"
		}
		return fmt.Sprint(*p)
	}
	return "+" + v(added) + " −" + v(removed)
}

func commandDetail(c model.Command) string {
	d := statusText(c.Status)
	if c.ExitCode != nil {
		d += fmt.Sprintf(" · exit %d", *c.ExitCode)
	}
	if c.TestRunner != "" {
		d += " · test runner: " + c.TestRunner
	}
	return d
}

func testDetail(t model.TestRun) string {
	d := t.Runner + " · " + statusText(t.Outcome)
	if t.CountsSource != "" {
		d += " · " + TestCountsCell(t)
	}
	return d
}

// formatOffset renders an offset from the session start as "+HH:MM:SS".
func formatOffset(d time.Duration) string {
	sign := "+"
	if d < 0 {
		sign, d = "-", -d
	}
	h := int(d / time.Hour)
	m := int(d % time.Hour / time.Minute)
	s := int(d % time.Minute / time.Second)
	return fmt.Sprintf("%s%02d:%02d:%02d", sign, h, m, s)
}
