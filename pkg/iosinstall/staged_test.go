package iosinstall

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeStage stands in for the device's staging folder and installation proxy.
type fakeStage struct {
	mu         sync.Mutex
	log        []string
	pushErr    error
	installErr error
	zipErr     error
	gate       chan struct{} // when set, a push waits for it
	pushing    chan struct{} // when set, closed as the first push begins
	deaf       bool          // a push does not end when it is told to stop
}

func (f *fakeStage) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
}

func (f *fakeStage) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

func (f *fakeStage) use(t *testing.T) string {
	t.Helper()
	oPush, oRemove, oSweep, oInstall, oZip, oAvail := stagePush, stageRemove, stageSweep, stageInstall, zipconduitInstall, devicectlAvailable
	oRelease := releaseTimeout
	stagedMu.Lock()
	stagedCopies, stagedSwept, stagedFails, stagedSerial = map[string]*stagedCopy{}, map[string]bool{}, map[string]int{}, 0
	stagedAllowed = map[string]bool{}
	stagedMu.Unlock()
	AllowStaging("U")
	t.Cleanup(func() {
		ReleaseStaged("U")
		releaseTimeout = oRelease
		stagePush, stageRemove, stageSweep, stageInstall, zipconduitInstall, devicectlAvailable = oPush, oRemove, oSweep, oInstall, oZip, oAvail
	})
	name := func(remote string) string { // PublicStaging/maestro-runner-<pid>-<n>.ipa -> n
		return strings.TrimSuffix(remote[strings.LastIndex(remote, "-")+1:], ".ipa")
	}
	devicectlAvailable = func() bool { return false }
	stagePush = func(_, _, remote string, stop <-chan struct{}) error {
		if f.pushing != nil && name(remote) == "1" {
			close(f.pushing)
		}
		if f.gate != nil {
			if f.deaf {
				stop = nil
			}
			select {
			case <-f.gate:
			case <-stop:
				f.add("stop " + name(remote))
				return errors.New("closed")
			}
		}
		f.add("push " + name(remote))
		return f.pushErr
	}
	stageRemove = func(_, remote string) error { f.add("remove " + name(remote)); return nil }
	stageSweep = func(string, <-chan struct{}) error { f.add("sweep"); return nil }
	stageInstall = func(_, remote string) error { f.add("install " + name(remote)); return f.installErr }
	zipconduitInstall = func(_, _ string) error { f.add("zipconduit"); return f.zipErr }
	ipa := filepath.Join(t.TempDir(), "App.ipa")
	if err := os.WriteFile(ipa, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	return ipa
}

func want(t *testing.T, f *fakeStage, calls ...string) {
	t.Helper()
	if got := f.calls(); !reflect.DeepEqual(got, calls) {
		t.Errorf("calls = %v, want %v", got, calls)
	}
}

func TestStagedInstallIsOffWithoutTheSwitch(t *testing.T) {
	t.Setenv(stagedEnv, "")
	f := &fakeStage{}
	ipa := f.use(t)
	if _, err := Install("U", ipa); err != nil {
		t.Fatal(err)
	}
	want(t, f, "zipconduit")
}

func TestAnAppFolderIsNotStaged(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{}
	f.use(t)
	if _, err := Install("U", "/a/App.app"); err != nil {
		t.Fatal(err)
	}
	want(t, f, "zipconduit")
}

// A driver that did not ask for staged installs gets the usual one, whatever
// the switch says.
func TestStagedInstallIsOffForADriverThatDoesNotAllowIt(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{}
	ipa := f.use(t)
	ReleaseStaged("U")
	if _, err := Install("U", ipa); err != nil {
		t.Fatal(err)
	}
	want(t, f, "zipconduit")
}

// A run that ends, or is interrupted, while a copy is on its way stops that
// copy and removes what has arrived.
func TestReleaseStopsACopyOnItsWay(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{gate: make(chan struct{}), pushing: make(chan struct{})}
	ipa := f.use(t)
	stamp, err := fileStamp(ipa)
	if err != nil {
		t.Fatal(err)
	}
	startCopy("U", ipa, stamp)
	<-f.pushing
	ReleaseStaged("U")
	want(t, f, "sweep", "stop 1", "remove 1")
}

// A phone that answers nothing does not hold the end of the run up.
func TestReleaseGivesUpOnAPhoneThatDoesNotAnswer(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{gate: make(chan struct{}), pushing: make(chan struct{}), deaf: true}
	ipa := f.use(t)
	releaseTimeout = 20 * time.Millisecond
	c := startCopy("U", ipa, "")
	<-f.pushing
	begun := time.Now()
	ReleaseStaged("U")
	if took := time.Since(begun); took > 5*time.Second {
		t.Errorf("ReleaseStaged took %v", took)
	}
	want(t, f, "sweep")
	// The phone answers after all: the copy is still removed.
	close(f.gate)
	<-c.done
	for end := time.Now().Add(5 * time.Second); len(f.calls()) < 3 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	want(t, f, "sweep", "push 1", "remove 1")
}

// An install still running as the run lets go of the phone sends no next copy.
func TestNoCopyIsSentAfterRelease(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{}
	ipa := f.use(t)
	stageInstall = func(_, _ string) error { ReleaseStaged("U"); return nil }
	if _, err := Install("U", ipa); err != nil {
		t.Fatal(err)
	}
	stagedMu.Lock()
	defer stagedMu.Unlock()
	if c := stagedCopies["U"]; c != nil {
		t.Errorf("%s was sent after the run had let go of the phone", c.remote)
	}
}

// The second install uses the copy sent while the flow ran, and the run's end
// removes the one left over.
func TestStagedInstallSendsTheNextCopyAhead(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{}
	ipa := f.use(t)
	for i := 0; i < 2; i++ {
		if _, err := Install("U", ipa); err != nil {
			t.Fatal(err)
		}
		stagedMu.Lock()
		c := stagedCopies["U"]
		stagedMu.Unlock()
		<-c.done
	}
	want(t, f, "sweep", "push 1", "install 1", "push 2", "install 2", "push 3")
	ReleaseStaged("U")
	ReleaseStaged("U") // nothing left: no second removal
	want(t, f, "sweep", "push 1", "install 1", "push 2", "install 2", "push 3", "remove 3")
}

// An install that comes before its copy has arrived waits for it.
func TestStagedInstallWaitsForACopyOnItsWay(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{gate: make(chan struct{}), pushing: make(chan struct{})}
	ipa := f.use(t)
	done := make(chan error, 1)
	go func() { _, err := Install("U", ipa); done <- err }()
	<-f.pushing
	select {
	case <-done:
		t.Fatal("the install ended before its copy had arrived")
	case <-time.After(50 * time.Millisecond):
	}
	want(t, f, "sweep")
	close(f.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.calls(); len(got) < 3 || got[1] != "push 1" || got[2] != "install 1" {
		t.Errorf("calls = %v", got)
	}
}

func TestAChangedFileIsSentAgain(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{}
	ipa := f.use(t)
	if _, err := Install("U", ipa); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ipa, []byte("another build"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install("U", ipa); err != nil {
		t.Fatal(err)
	}
	got := f.calls()
	if got[len(got)-1] == "push 4" { // the copy after the second install may or may not have run yet
		got = got[:len(got)-1]
	}
	if w := []string{"sweep", "push 1", "install 1", "push 2", "remove 2", "push 3", "install 3"}; !reflect.DeepEqual(got, w) {
		t.Errorf("calls = %v, want %v", got, w)
	}
}

func TestStagingFailuresFallBackToTheZipConduit(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	for name, f := range map[string]*fakeStage{
		"push":    {pushErr: errors.New("no space")},
		"install": {installErr: errors.New("MissingPackagePath")},
	} {
		t.Run(name, func(t *testing.T) {
			ipa := f.use(t)
			if path, err := Install("U", ipa); err != nil || path != GoIOS {
				t.Fatalf("Install = %v, %v", path, err)
			}
			got := f.calls()
			if got[len(got)-1] != "zipconduit" || got[len(got)-2] != "remove 1" {
				t.Errorf("calls = %v, want the staged copy removed and then the zip conduit", got)
			}
		})
	}
}

// One failure is let past, and the next install is staged again. Two in a row
// end staging for the run, so a phone whose copies stall costs two waits and
// not one per flow.
func TestStagingStopsAfterTwoFailuresInARow(t *testing.T) {
	t.Setenv(stagedEnv, "1")
	f := &fakeStage{}
	ipa := f.use(t)
	install := func(stageErr error) string {
		t.Helper()
		f.mu.Lock()
		f.log, f.installErr = nil, stageErr
		f.mu.Unlock()
		if _, err := Install("U", ipa); err != nil {
			t.Fatal(err)
		}
		staged, zip := false, false
		for _, c := range f.calls() {
			staged = staged || strings.HasPrefix(c, "install")
			zip = zip || c == "zipconduit"
		}
		switch {
		case staged && zip:
			return "fell back"
		case staged:
			return "staged"
		case zip:
			return "usual"
		}
		return "nothing"
	}
	bad := errors.New("MissingPackagePath")
	for i, c := range []struct {
		err  error
		want string
	}{{bad, "fell back"}, {nil, "staged"}, {bad, "fell back"}, {bad, "fell back"}, {nil, "usual"}, {nil, "usual"}} {
		if got := install(c.err); got != c.want {
			t.Errorf("install %d: %s, want %s", i+1, got, c.want)
		}
	}
}

func TestInstallAnswer(t *testing.T) {
	for _, c := range []struct {
		m    map[string]interface{}
		done bool
		err  string
	}{
		{map[string]interface{}{"Status": "VerifyingApplication", "PercentComplete": uint64(40)}, false, ""},
		{map[string]interface{}{"Status": "Complete"}, true, ""},
		{map[string]interface{}{"Error": "ApplicationVerificationFailed", "ErrorDescription": "bad profile"}, false, "ApplicationVerificationFailed: bad profile"},
		{map[string]interface{}{"Error": "MissingPackagePath"}, false, "MissingPackagePath"},
	} {
		done, err := installAnswer(c.m)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if done != c.done || msg != c.err {
			t.Errorf("installAnswer(%v) = %v, %q", c.m, done, msg)
		}
	}
}
