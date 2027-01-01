package wda

import (
	"os"
	"strconv"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// A tapped element gets this long to stop moving, read this often
// (Maestro.kt:788-789).
const (
	elementStableLimit  = 3 * time.Second
	elementStableSample = 100 * time.Millisecond
)

// settleOn reports whether MAESTRO_WDA_SETTLE is set. The driver then waits
// for the screen the way Maestro does on iOS, where it is Maestro's only wait:
// XCTest's wait for quiescence is off on both sides.
func settleOn() bool {
	return os.Getenv("MAESTRO_WDA_SETTLE") != ""
}

// settleLimit is how long a settle waits for a still screen:
// MAESTRO_WDA_SETTLE_LIMIT_MS, or screenSettleLimit when that is unset or not
// a whole number above 0. A screen that never stops changing costs all of it
// before every action, and a shorter limit gives up sooner; on a screen that
// does come to rest later than the limit, the action goes out while it moves.
// After the flow's own swipe or scroll it is never less than
// screenSettleLimit: what was swiped runs on after the finger lifts, and a
// picker wheel takes about 2 s to come to rest and has no new value until then.
// Nor after typed text: at 1 s, 7 of 51 taps that followed typing went out
// before the screen was still, and at 3 s none did.
func (d *Driver) settleLimit() time.Duration {
	if ms, err := strconv.Atoi(os.Getenv("MAESTRO_WDA_SETTLE_LIMIT_MS")); err == nil && ms > 0 {
		if d.slowToRest {
			return max(time.Duration(ms)*time.Millisecond, screenSettleLimit)
		}
		return time.Duration(ms) * time.Millisecond
	}
	return screenSettleLimit
}

// screenHeldStill waits for two identical screenshots, Maestro's 3 s at most
// (IOSDriver.kt:692) unless settleLimit is set to something else, and reports
// whether they came.
func (d *Driver) screenHeldStill() bool {
	_, still, _ := d.waitForStillScreen(d.settleLimit())
	return still
}

// settleBefore waits for the screen to hold still before a swipe or a scroll,
// as Maestro's iOS driver does before every swipe (IOSDriver.kt:269). Element
// taps wait after their lookup instead (settleBeforeTap).
func (d *Driver) settleBefore(step flow.Step) {
	if !settleOn() {
		return
	}
	switch step.(type) {
	case *flow.SwipeStep, *flow.ScrollStep:
		d.settleScreen()
	}
}

// settleAfter waits for the screen to hold still after a step that changes
// it, as Maestro does after every tap, swipe, scroll, inputText, eraseText,
// pressKey, back, openLink and setOrientation (Maestro.kt:129, 182, 195, 205,
// 213, 470, 525, 585, 592, 722; Orchestra.kt:1254). hideKeyboard presses a key
// here, so it settles as pressKey does, and dragAndDrop, which Maestro lacks,
// as a swipe does. It also keeps track of the swipe or scroll the next element
// tap must let come to rest: set by one, cleared by launchApp and by the next
// tap that happens (Maestro.kt:88, 181-212, 387), so not by an optional tapOn
// that found nothing.
func (d *Driver) settleAfter(step flow.Step, result *core.CommandResult) {
	switch s := step.(type) {
	case *flow.SwipeStep, *flow.ScrollStep, *flow.ScrollUntilVisibleStep:
		if result.Success {
			d.recentScroll = true
		}
	case *flow.LaunchAppStep:
		d.recentScroll = false
	case *flow.TapOnStep:
		pointTap := s.Point != "" && s.Selector.IsEmpty()
		if result.Success && (result.Element != nil || pointTap) {
			d.recentScroll = false
		}
	case *flow.DoubleTapOnStep, *flow.LongPressOnStep, *flow.TapOnPointStep:
		if result.Success {
			d.recentScroll = false
		}
	}
	if !result.Success || !settleOn() {
		return
	}
	switch step.(type) {
	case *flow.TapOnStep, *flow.DoubleTapOnStep, *flow.LongPressOnStep, *flow.TapOnPointStep,
		*flow.SwipeStep, *flow.ScrollStep, *flow.ScrollUntilVisibleStep, *flow.DragAndDropStep,
		*flow.InputTextStep, *flow.InputRandomStep, *flow.PasteTextStep, *flow.EraseTextStep,
		*flow.PressKeyStep, *flow.HideKeyboardStep, *flow.BackStep, *flow.OpenLinkStep,
		*flow.SetOrientationStep:
		d.settleScreen()
	}
}

// settleBeforeTap waits, with MAESTRO_WDA_SETTLE set, for the screen to hold
// still between an element's lookup and the tap on it, as Maestro does before
// every element tap (Maestro.kt:228). Momentum can outlast that check, so after
// a swipe or scroll, and when the screen never held still, it also waits for
// the element itself to stop moving and moves the tap to where it came to rest
// (Maestro.kt:230-242).
func (d *Driver) settleBeforeTap(sel flow.Selector, info *core.ElementInfo) *core.ElementInfo {
	if !settleOn() || info == nil {
		return info
	}
	if d.screenHeldStill() && !d.recentScroll {
		return info
	}
	info.Bounds = d.restingBounds(sel, info)
	return info
}

// restingBounds reads the element's bounds about every 100 ms until two reads
// in a row agree, for at most 3 s, and returns the last it read
// (Maestro.kt:290-333). An element with a WDA id costs a rect read each time;
// one found in the page source costs a page source. The lookup's bounds count
// as the first read: the screen settle came between the two, which puts them
// further apart than Maestro's two fresh hierarchy reads.
func (d *Driver) restingBounds(sel flow.Selector, info *core.ElementInfo) core.Bounds {
	last := info.Bounds
	deadline := time.Now().Add(elementStableLimit)
	for {
		if b, ok := d.readBounds(sel, info.ID); ok {
			if b == last {
				return b
			}
			last = b
		}
		if !time.Now().Add(elementStableSample).Before(deadline) {
			logger.Debug("[wda] %s still moving after %v: tapping where it was last seen", selectorLog(sel), elementStableLimit)
			return last
		}
		time.Sleep(elementStableSample)
	}
}

// readBounds reads the element's bounds again the way its lookup found them:
// through its WDA id when it has one, else from a page source.
func (d *Driver) readBounds(sel flow.Selector, id string) (core.Bounds, bool) {
	if id != "" {
		x, y, w, h, err := d.client.ElementRect(id)
		return core.Bounds{X: x, Y: y, Width: w, Height: h}, err == nil && w > 0 && h > 0
	}
	var found *core.ElementInfo
	var err error
	if sel.HasRelativeSelector() {
		found, err = d.findElementRelativeOnce(sel)
	} else {
		found, err = d.findElementByPageSourceOnce(sel)
	}
	if err != nil || found == nil {
		return core.Bounds{}, false
	}
	return found.Bounds, true
}
