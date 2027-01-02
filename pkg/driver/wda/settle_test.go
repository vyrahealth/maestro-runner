package wda

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// screenWDA is a fake WDA for the settle: one element, el1, found by id, whose
// rect reads play xs in turn (the last repeating), and screenshots that are
// all the same unless moving is set. It logs the requests that matter, in
// order: "screenshot", "rect", "click", "tap", "actions", "drag", "source".
type screenWDA struct {
	mu     sync.Mutex
	xs     []int
	moving bool
	shots  int
	rects  int
	log    []string
}

func (f *screenWDA) start(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f.mu.Lock()
		defer f.mu.Unlock()
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/screenshot"):
			f.log = append(f.log, "screenshot")
			f.shots++
			frame := "still"
			if f.moving {
				frame = fmt.Sprintf("frame-%d", f.shots)
			}
			jsonResponse(w, map[string]interface{}{"value": base64.StdEncoding.EncodeToString([]byte(frame))})
		case strings.HasSuffix(p, "/elements"):
			id := "el1"
			if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "XCUIElementTypeKeyboard") {
				id = "keyboard"
			}
			jsonResponse(w, map[string]interface{}{"value": []map[string]interface{}{{"ELEMENT": id}}})
		case strings.HasSuffix(p, "/element/keyboard/rect"):
			jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"x": 0, "y": 600, "width": 390, "height": 244}})
		case strings.HasSuffix(p, "/element/el1/rect"):
			f.log = append(f.log, "rect")
			x := 100
			if len(f.xs) > 0 {
				x = f.xs[min(f.rects, len(f.xs)-1)]
			}
			f.rects++
			jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"x": x, "y": 400, "width": 80, "height": 40}})
		case strings.HasSuffix(p, "/element/el1/displayed"):
			jsonResponse(w, map[string]interface{}{"value": true})
		case strings.HasSuffix(p, "/element/el1/click"):
			f.log = append(f.log, "click")
			jsonResponse(w, map[string]interface{}{"value": nil})
		case strings.HasSuffix(p, "/wda/tap"):
			f.log = append(f.log, "tap")
			jsonResponse(w, map[string]interface{}{"value": nil})
		case strings.HasSuffix(p, "/actions"):
			f.log = append(f.log, "actions")
			jsonResponse(w, map[string]interface{}{"value": nil})
		case strings.HasSuffix(p, "/wda/dragfromtoforduration"):
			f.log = append(f.log, "drag")
			jsonResponse(w, map[string]interface{}{"value": nil})
		case strings.HasSuffix(p, "/source"):
			f.log = append(f.log, "source")
			jsonResponse(w, map[string]interface{}{"value": `<?xml version="1.0"?>
<AppiumAUT>
  <XCUIElementTypeApplication name="App" x="0" y="0" width="390" height="844" visible="true">
    <XCUIElementTypeButton label="Continue" x="40" y="700" width="310" height="50" visible="true" enabled="true"/>
  </XCUIElementTypeApplication>
</AppiumAUT>`})
		default:
			jsonResponse(w, map[string]interface{}{"value": nil})
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// steps is the request log, joined for comparison.
func (f *screenWDA) steps() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, ",")
}

var tapByID = &flow.TapOnStep{Selector: flow.Selector{ID: "go"}}

func shortenScreenSettle(t *testing.T, ms int) {
	t.Helper()
	t.Setenv("MAESTRO_WDA_SETTLE_LIMIT_MS", "") // it wins over screenSettleLimit
	orig := screenSettleLimit
	screenSettleLimit = time.Duration(ms) * time.Millisecond
	t.Cleanup(func() { screenSettleLimit = orig })
}

// With the switch, an element tap waits for a still screen between its
// lookup and the tap (Maestro.kt:228), and the screen settles again after it.
// On a still screen each settle is two screenshots.
func TestSettleAroundAnElementTap(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	if res := d.Execute(tapByID); !res.Success {
		t.Fatalf("tap failed: %s", res.Message)
	}
	if got, want := f.steps(), "rect,screenshot,screenshot,tap,screenshot,screenshot"; got != want {
		t.Errorf("requests %s, want %s", got, want)
	}
}

// Without it, nothing is added: the tap is the lookup and the touch.
func TestNoSettleWithoutTheSwitch(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "")
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	if res := d.Execute(tapByID); !res.Success {
		t.Fatalf("tap failed: %s", res.Message)
	}
	if got, want := f.steps(), "rect,tap"; got != want {
		t.Errorf("requests %s, want %s", got, want)
	}
}

// The steps Maestro settles after, and one it does not.
func TestSettleAfterStepsThatChangeTheScreen(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	for _, tc := range []struct {
		name string
		step flow.Step
		want string
	}{
		{"point tap", &flow.TapOnPointStep{X: 10, Y: 20}, "tap,screenshot,screenshot"},
		// A swipe waits for a still screen before it too (IOSDriver.kt:269).
		{"swipe", &flow.SwipeStep{Direction: "UP"}, "screenshot,screenshot,actions,screenshot,screenshot"},
		{"scroll", &flow.ScrollStep{Direction: "DOWN"}, "screenshot,screenshot,actions,screenshot,screenshot"},
		{"press key", &flow.PressKeyStep{Key: "Enter"}, "screenshot,screenshot"},
		{"a read changes nothing", &flow.CopyTextFromStep{Selector: flow.Selector{ID: "go"}}, "rect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &screenWDA{}
			d := createTestDriver(f.start(t))
			if res := d.Execute(tc.step); !res.Success {
				t.Fatalf("step failed: %s", res.Message)
			}
			if got := f.steps(); got != tc.want {
				t.Errorf("requests %s, want %s", got, tc.want)
			}
		})
	}
}

// A failed step is not waited on, as in Maestro, where the command throws.
func TestNoSettleAfterAFailedStep(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	if res := d.Execute(&flow.BackStep{}); res.Success {
		t.Fatal("back is not supported on iOS")
	}
	if got := f.steps(); got != "" {
		t.Errorf("requests %s, want none", got)
	}
}

// The settle before an action after a screen-moving step is the default's
// wait; with the switch the screen settle after that step has already done it.
func TestSettleReplacesTheDefaultSettleBeforeATap(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	d.screenMayMove = true
	d.Execute(&flow.TapOnPointStep{X: 10, Y: 20})
	if got, want := f.steps(), "tap,screenshot,screenshot"; got != want {
		t.Errorf("requests %s, want %s", got, want)
	}
}

// After a scroll the element is read again until it has stopped moving,
// and the step reports where it came to rest (Maestro.kt:230-242). Two reads
// agreeing is enough; the lookup's own read counts as the first.
func TestElementTapAfterAScrollWaitsForTheElementToRest(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	// The lookup reads x=100; the list is still gliding: 120, 130, then rests.
	f := &screenWDA{xs: []int{100, 120, 130, 130}}
	d := createTestDriver(f.start(t))
	d.recentScroll = true
	res := d.Execute(tapByID)
	if !res.Success {
		t.Fatalf("tap failed: %s", res.Message)
	}
	if got, want := f.steps(), "rect,screenshot,screenshot,rect,rect,rect,tap,screenshot,screenshot"; got != want {
		t.Errorf("requests %s, want %s", got, want)
	}
	if res.Element == nil || res.Element.Bounds.X != 130 {
		t.Errorf("tapped element at %+v, want it where it came to rest (x=130)", res.Element)
	}
	if d.recentScroll {
		t.Error("the tap should use up the scroll")
	}
}

// An element that has not moved costs one more read after a scroll.
func TestElementAtRestAfterAScrollCostsOneRead(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	d.recentScroll = true
	d.Execute(tapByID)
	if got, want := f.steps(), "rect,screenshot,screenshot,rect,tap,screenshot,screenshot"; got != want {
		t.Errorf("requests %s, want %s", got, want)
	}
}

// A screen that never holds still gets the element's resting place read too,
// in place of the hierarchy settle Maestro falls back on.
func TestElementTapOnAMovingScreenWaitsForTheElementToRest(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "1")
	shortenScreenSettle(t, 200)
	f := &screenWDA{moving: true}
	d := createTestDriver(f.start(t))
	start := time.Now()
	res := d.Execute(tapByID)
	if !res.Success {
		t.Fatalf("tap failed: %s", res.Message)
	}
	if f.rects != 2 {
		t.Errorf("rect reads = %d, want the lookup's and one more", f.rects)
	}
	// Two settles at the limit, one before the tap and one after it.
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond || elapsed > 3*time.Second {
		t.Errorf("took %v, want the two limits", elapsed)
	}
}

// An element with no WDA id, found in the page source, is read again from the
// page source.
func TestRestingBoundsWithoutAnIDReadsThePageSource(t *testing.T) {
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	b := d.restingBounds(flow.Selector{Text: "Continue"}, &core.ElementInfo{Bounds: core.Bounds{X: 40, Y: 700, Width: 310, Height: 50}})
	if b != (core.Bounds{X: 40, Y: 700, Width: 310, Height: 50}) {
		t.Errorf("bounds %+v", b)
	}
	if got := f.steps(); got != "source" {
		t.Errorf("requests %s, want one page source", got)
	}
}

// A swipe or a scroll marks the next element tap to wait for the element; a
// tap, of any kind, or a launch clears it (Maestro.kt:88, 181-212, 387).
func TestRecentScrollIsSetByAScrollAndUsedByTheNextTap(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE", "")
	f := &screenWDA{}
	d := createTestDriver(f.start(t))
	d.Execute(&flow.SwipeStep{Direction: "UP"})
	if !d.recentScroll {
		t.Fatal("a swipe should mark a recent scroll")
	}
	d.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{ID: "go"}})
	if !d.recentScroll {
		t.Fatal("an assertion does not use it up")
	}
	d.Execute(&flow.TapOnPointStep{X: 1, Y: 1})
	if d.recentScroll {
		t.Fatal("a point tap uses it up too")
	}
	d.Execute(&flow.ScrollStep{Direction: "DOWN"})
	d.settleAfter(&flow.LaunchAppStep{}, &core.CommandResult{})
	if d.recentScroll {
		t.Fatal("launchApp clears it")
	}
}

// An optional tapOn that finds nothing taps nothing, so the scroll is still
// there for the next tap to let come to rest (performTap clears it in Maestro,
// Maestro.kt:387).
func TestRecentScrollOutlivesAnOptionalTapThatFoundNothing(t *testing.T) {
	d := createTestDriver((&screenWDA{}).start(t))
	d.recentScroll = true
	d.settleAfter(&flow.TapOnStep{Selector: flow.Selector{Text: "Not now"}, BaseStep: flow.BaseStep{Optional: true}},
		core.SuccessResult("Optional element not found, skipping tap", nil))
	if !d.recentScroll {
		t.Error("a tap that did not happen should leave the scroll marked")
	}
	d.settleAfter(&flow.TapOnStep{Selector: flow.Selector{Text: "Item"}}, core.SuccessResult("Tapped element", &core.ElementInfo{}))
	if d.recentScroll {
		t.Error("a tap that happened uses it up")
	}
}

// MAESTRO_WDA_SETTLE_LIMIT_MS replaces the 3 s limit; anything that is not a
// whole number above 0 leaves it.
func TestSettleLimit(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want time.Duration
	}{
		{"", 3 * time.Second},
		{"1000", time.Second},
		{"4500", 4500 * time.Millisecond},
		{"0", 3 * time.Second},
		{"-1", 3 * time.Second},
		{"1s", 3 * time.Second},
	} {
		t.Setenv("MAESTRO_WDA_SETTLE_LIMIT_MS", tc.env)
		if got := (&Driver{}).settleLimit(); got != tc.want {
			t.Errorf("limit for %q = %v, want %v", tc.env, got, tc.want)
		}
	}
}

// A limit shorter than one screenshot still compares two: a still screen is
// reported as still, and the settle does not turn itself off.
func TestSettleComparesTwoScreenshotsWhateverTheLimit(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE_LIMIT_MS", "1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		jsonResponse(w, map[string]interface{}{"value": base64.StdEncoding.EncodeToString([]byte("still"))})
	}))
	t.Cleanup(server.Close)
	if !createTestDriver(server).screenHeldStill() {
		t.Error("a still screen was not seen as still")
	}
}

// The limit holds for the settle before an action and for the ones
// MAESTRO_WDA_SETTLE adds: neither waits out the 3 s on a screen that never
// stops changing.
func TestSettleLimitOnAScreenThatNeverStops(t *testing.T) {
	t.Setenv("MAESTRO_WDA_SETTLE_LIMIT_MS", "50")
	for _, settle := range []string{"", "1"} {
		t.Setenv("MAESTRO_WDA_SETTLE", settle)
		f := &screenWDA{moving: true}
		d := createTestDriver(f.start(t))
		start := time.Now()
		for range 2 { // the second tap settles first, as the first moved the screen
			if res := d.Execute(tapByID); !res.Success {
				t.Fatalf("MAESTRO_WDA_SETTLE=%q: tap failed: %s", settle, res.Message)
			}
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("MAESTRO_WDA_SETTLE=%q: two taps took %v with a 50 ms limit", settle, took)
		}
		if got := f.steps(); !strings.Contains(got, "screenshot,screenshot") {
			t.Errorf("MAESTRO_WDA_SETTLE=%q: no settle in %s", settle, got)
		}
	}
}

// What the flow's own swipe or scroll set going keeps the full 3 s, whatever
// the limit: a picker wheel takes about 2 s to come to rest and has no new
// value until then, so a tap on Done at 1 s saved the old one. So does typed
// text, whose keyboard may still be moving. A check between the step and the
// tap changes nothing, and the tap after that one is back on the limit.
func TestSettleLimitLeavesSwipesAndTypingTheirFullWait(t *testing.T) {
	shortenScreenSettle(t, 800)
	t.Setenv("MAESTRO_WDA_SETTLE_LIMIT_MS", "50")
	check := &flow.AssertVisibleStep{Selector: flow.Selector{ID: "go"}}
	for _, settle := range []string{"", "1"} {
		t.Setenv("MAESTRO_WDA_SETTLE", settle)
		for _, move := range []flow.Step{&flow.SwipeStep{Direction: "UP"}, &flow.ScrollStep{Direction: "DOWN"}, &flow.InputTextStep{Text: "apple"}} {
			f := &screenWDA{moving: true}
			d := createTestDriver(f.start(t))
			run := func(steps ...flow.Step) time.Duration {
				t.Helper()
				start := time.Now()
				for _, s := range steps {
					if res := d.Execute(s); !res.Success {
						t.Fatalf("MAESTRO_WDA_SETTLE=%q: %s failed: %s", settle, s.Type(), res.Message)
					}
				}
				return time.Since(start)
			}
			if took := run(move, check, tapByID); took < screenSettleLimit {
				t.Errorf("MAESTRO_WDA_SETTLE=%q: the tap after %T went out after %v, before the full wait", settle, move, took)
			}
			if took := run(tapByID); took >= screenSettleLimit {
				t.Errorf("MAESTRO_WDA_SETTLE=%q: the next tap took %v, want the 50 ms limit again", settle, took)
			}
		}
	}
}
