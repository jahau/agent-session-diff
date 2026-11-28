package render

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jahau/agent-session-diff/internal/compare"
	"github.com/jahau/agent-session-diff/internal/model"
)

func at(sec int) *time.Time {
	t := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC).Add(time.Duration(sec) * time.Second)
	return &t
}

func ptr(v int) *int { return &v }

// timelineSessions: A has timestamps on everything except one command; B starts an hour later
// and records completion times.
func timelineSessions() (*model.Session, *model.Session) {
	a := &model.Session{Label: "a", Format: model.FormatClaudeCode, FirstTime: at(0),
		FileChanges: []model.FileChange{
			{Seq: 1, Path: "config/config.go", Op: model.OpModify, Status: model.StatusSucceeded, Timestamp: at(70), Added: ptr(3), Removed: ptr(0), Order: 30},
		},
		Commands: []model.Command{
			{Seq: 1, Text: "go test ./...", Status: model.StatusSucceeded, Timestamp: at(5), TimestampKind: "call", TestRunner: "go test", Order: 10},
			{Seq: 2, Text: "go vet ./...", Status: model.StatusUnknown, Order: 40},
			{Seq: 3, Text: "make lint", Status: model.StatusFailed, ExitCode: ptr(2), Timestamp: at(70), TimestampKind: "call", Order: 20},
		},
		Tests: []model.TestRun{{CommandSeq: 1, Command: "go test ./...", Runner: "go test", Outcome: model.StatusSucceeded, Timestamp: at(5)}},
	}
	b := &model.Session{Label: "b", Format: model.FormatCodex, FirstTime: at(3600),
		Commands: []model.Command{
			{Seq: 1, Text: "cargo test", Status: model.StatusSucceeded, ExitCode: ptr(0), Timestamp: at(3605), TimestampKind: "completion", TestRunner: "cargo test", Order: 1},
		},
		Tests: []model.TestRun{{CommandSeq: 1, Command: "cargo test", Runner: "cargo test", Outcome: model.StatusSucceeded, Timestamp: at(3605),
			CountsSource: "summary line", Passed: ptr(4), Failed: ptr(0)}},
	}
	return a, b
}

func TestTimelineOrdersByOffsetLaneAndRecordedOrder(t *testing.T) {
	tl := BuildTimeline(timelineSessions())
	var got []string
	for _, ev := range tl.Timed {
		got = append(got, ev.Offset+" "+ev.Lane+" "+ev.Kind+" #"+strconv.Itoa(ev.Seq))
	}
	want := []string{
		"+00:00:05 A command #1", // same offset in both lanes: A first, then the command before its test run
		"+00:00:05 A test #1",
		"+00:00:05 B command #1",
		"+00:00:05 B test #1",
		"+00:01:10 A command #3", // same time as the file change but recorded earlier
		"+00:01:10 A file #1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("timed events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTimelineListsMissingTimestampsSeparately(t *testing.T) {
	tl := BuildTimeline(timelineSessions())
	if len(tl.Untimed[0]) != 1 || len(tl.Untimed[1]) != 0 {
		t.Fatalf("untimed = %d/%d, want 1/0", len(tl.Untimed[0]), len(tl.Untimed[1]))
	}
	ev := tl.Untimed[0][0]
	if ev.Seq != 2 || ev.Offset != "" || ev.Recorded != compare.NotRecorded || ev.TimeNote != "" {
		t.Errorf("untimed event = %+v", ev)
	}
	if tl.Counts[0] != (TimelineCounts{Files: 1, Commands: 3, Tests: 1, WithoutTimestamp: 1}) {
		t.Errorf("counts A = %+v", tl.Counts[0])
	}
	var buf bytes.Buffer
	if err := HTMLWithOptions(&buf, compare.Compare(timelineSessionsPair()), HTMLOptions{Timeline: true}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"Without a recorded timestamp", "time not recorded", "go vet ./..."} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
}

func timelineSessionsPair() (*model.Session, *model.Session, []string) {
	a, b := timelineSessions()
	return a, b, nil
}

func TestTimelineNeverInfersDurationsOrOutcomes(t *testing.T) {
	tl := BuildTimeline(timelineSessions())
	for _, ev := range tl.All() {
		if ev.Kind == KindCommand && ev.Seq == 2 && ev.Lane == "A" {
			if ev.Detail != "no result recorded" {
				t.Errorf("unknown status shown as %q", ev.Detail)
			}
		}
		for _, banned := range []string{"took", "duration", "elapsed", "ms", "passed (inferred)"} {
			if strings.Contains(ev.Detail, banned) {
				t.Errorf("detail %q contains %q", ev.Detail, banned)
			}
		}
	}
	// A session with no timestamps at all has no offsets and no timed lane.
	a := &model.Session{Label: "a", Commands: []model.Command{{Seq: 1, Text: "ls", Status: model.StatusSucceeded}}}
	b := &model.Session{Label: "b"}
	tl = BuildTimeline(a, b)
	if len(tl.Timed) != 0 || len(tl.Untimed[0]) != 1 || tl.Start[0] != compare.NotRecorded {
		t.Errorf("untimed-only session: %+v", tl)
	}
}

func TestTimelineHTMLEscapesAndStaysInert(t *testing.T) {
	r := hostile()
	r.A.FirstTime = at(0)
	r.A.Commands[0].Timestamp = at(1)
	var buf bytes.Buffer
	if err := HTMLWithOptions(&buf, r, HTMLOptions{Timeline: true}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `<h2 id="timeline">Timeline</h2>`) {
		t.Fatal("timeline section missing")
	}
	if strings.Contains(out, "<script>") || strings.ContainsAny(out, "\x1b\x07") {
		t.Fatal("logged markup or control characters reached the timeline unescaped")
	}
	if !strings.Contains(out, `\x1b[31mred`) || !strings.Contains(out, "&lt;script&gt;") {
		t.Error("expected escaped content in the timeline")
	}
	for _, banned := range []string{"<script", "http://", "https://", "<link", "@import", " onclick", "javascript:"} {
		if strings.Contains(strings.ReplaceAll(out, "&lt;script", ""), banned) {
			t.Errorf("timeline HTML contains %q", banned)
		}
	}
}

func TestTimelineIsOptInAndDeterministic(t *testing.T) {
	r := compare.Compare(timelineSessionsPair())
	var plain, opts, t1, t2 bytes.Buffer
	_ = HTML(&plain, r)
	_ = HTMLWithOptions(&opts, r, HTMLOptions{})
	if plain.String() != opts.String() {
		t.Fatal("HTMLWithOptions without options differs from HTML")
	}
	if strings.Contains(plain.String(), "timeline") || strings.Contains(plain.String(), ".tl-") {
		t.Fatal("timeline markup or CSS present without the option")
	}
	_ = HTMLWithOptions(&t1, r, HTMLOptions{Timeline: true})
	_ = HTMLWithOptions(&t2, r, HTMLOptions{Timeline: true})
	if t1.String() != t2.String() {
		t.Fatal("timeline output is not deterministic")
	}
	for _, want := range []string{`href="#tl-file"`, `href="#tl-command"`, `href="#tl-test"`, `<th scope="col">Offset</th>`, "<caption>"} {
		if !strings.Contains(t1.String(), want) {
			t.Errorf("timeline lacks %q (category navigation or table fallback)", want)
		}
	}
}

func TestFormatOffset(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "+00:00:00", 65 * time.Second: "+00:01:05", 3*time.Hour + 2*time.Second: "+03:00:02", -5 * time.Second: "-00:00:05"} {
		if got := formatOffset(d); got != want {
			t.Errorf("formatOffset(%v) = %q, want %q", d, got, want)
		}
	}
}
