package wda

import (
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// Strict selectors reach an open permission prompt as the runner's own do:
// a tap answers the prompt the flow names, and a lookup that finds nothing
// answers one it does not name, since WDA's monitor is off for that flow.
func TestStrictTapAnswersANamedPrompt(t *testing.T) {
	t.Setenv("MAESTRO_STRICT_SELECTORS", "1")
	d, accepted := alertServer(t, true, "Don’t Allow", "Allow")
	step := &flow.TapOnStep{BaseStep: flow.BaseStep{StepType: flow.StepTapOn, TimeoutMs: 300}, Selector: textSelector("Don't Allow")}
	if r := d.Execute(step); !r.Success {
		t.Fatalf("tap failed: %v", r.Error)
	}
	if len(*accepted) != 1 || (*accepted)[0] != "Don’t Allow" {
		t.Errorf("accepted = %v, want [Don’t Allow]", *accepted)
	}
}

func TestStrictLookupAnswersAPromptTheFlowDoesNotName(t *testing.T) {
	t.Setenv("MAESTRO_STRICT_SELECTORS", "1")
	d, accepted := alertServer(t, true, "Don’t Allow", "Allow")
	d.PrepareForFlow([]flow.Step{
		&flow.LaunchAppStep{},
		&flow.TapOnStep{Selector: textSelector("Ask App Not to Track")},
	})
	lookFor(d)
	if len(*accepted) != 1 || (*accepted)[0] != "Allow" {
		t.Errorf("accepted = %v, want [Allow]", *accepted)
	}
}

func TestStrictAlertButtonMatchesTheWholeLabel(t *testing.T) {
	buttons := []string{"Don’t Allow", "Allow While Using App"}
	if b, ok := strictAlertButton("Allow", buttons); ok {
		t.Errorf("Allow matched %q, want nothing", b)
	}
	for pattern, want := range map[string]string{"Don't Allow": "Don’t Allow", "Allow.*": "Allow While Using App"} {
		if b, ok := strictAlertButton(pattern, buttons); !ok || b != want {
			t.Errorf("%s matched %q %v, want %q", pattern, b, ok, want)
		}
	}
}

// "Allow" is not the whole of any button of the photo prompt, so no strict tap
// can answer it and the lookup must.
func TestStrictLookupAnswersAPromptItsTapCannot(t *testing.T) {
	t.Setenv("MAESTRO_STRICT_SELECTORS", "1")
	d, accepted := alertServer(t, true, "Limit Access…", "Allow Full Access", "Don’t Allow")
	d.PrepareForFlow([]flow.Step{&flow.LaunchAppStep{}, &flow.TapOnStep{Selector: textSelector("Allow")}})
	lookFor(d)
	if len(*accepted) != 1 || (*accepted)[0] != "Allow Full Access" {
		t.Errorf("accepted = %v, want [Allow Full Access]", *accepted)
	}
}

// A prompt whose button the flow names in full is still the flow's.
func TestStrictLookupLeavesTheFlowsOwnPrompt(t *testing.T) {
	t.Setenv("MAESTRO_STRICT_SELECTORS", "1")
	d, accepted := alertServer(t, true, "Don’t Allow", "Allow")
	d.PrepareForFlow([]flow.Step{&flow.LaunchAppStep{}, &flow.TapOnStep{Selector: textSelector("Allow")}})
	lookFor(d)
	if len(*accepted) != 0 {
		t.Errorf("accepted = %v, want none", *accepted)
	}
}

// A prompt's title and message each match by themselves, as the elements they
// are to Maestro, and a part of one does not.
func TestStrictVisibilitySeesAPromptsTitle(t *testing.T) {
	t.Setenv("MAESTRO_STRICT_SELECTORS", "1")
	for text, want := range map[string]bool{
		"“Lab” Would Like to Access the Microphone": true,
		"For recording":        true,
		"Would Like to Access": false,
	} {
		d, _ := alertServer(t, true, "Don’t Allow", "Allow")
		step := &flow.AssertVisibleStep{BaseStep: flow.BaseStep{StepType: flow.StepAssertVisible, TimeoutMs: 300}, Selector: textSelector(text)}
		if r := d.Execute(step); r.Success != want {
			t.Errorf("assertVisible %q = %v, want %v", text, r.Success, want)
		}
	}
}
