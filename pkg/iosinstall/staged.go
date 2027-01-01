package iosinstall

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/afc"

	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// Staged installs: a suite that clears an app's state on a real device installs
// the same .ipa again and again, and most of that time is the copy. The zip
// conduit sends the app unpacked and the install waits for all of it. With
// MAESTRO_RUNNER_IOS_STAGED_INSTALL set, the .ipa is sent as it is, still
// compressed, to the device's PublicStaging folder, and installed from there by
// the installation proxy. iOS consumes the staged file, so the next copy is sent
// in the background as soon as an install is done, while the flow runs, and the
// next install usually finds it waiting. The install itself is a full one: the
// app's container, permissions and app groups go exactly as they do today.
//
// Only an .ipa over go-ios is staged. Whatever goes wrong with a staged copy,
// the install falls back to the zip conduit, and after two failures in a row
// the rest of the run does not stage: a copy that stalls holds its install up
// for as long as Timeout.
//
// Only a driver that calls AllowStaging gets them. Under the DeviceLab agent
// the app opened right after a staged install never starts.
const stagedEnv = "MAESTRO_RUNNER_IOS_STAGED_INSTALL"

const (
	stagingDir    = "PublicStaging"
	stagingPrefix = "maestro-runner-"
	// stagingChunk is how much one AFC write carries. Every write waits for the
	// device's answer, so small ones spend the copy on round trips.
	stagingChunk = 1 << 20
	// stagedMaxFailures is how many staged installs in a row may fail on a
	// device before the run stops trying.
	stagedMaxFailures = 2
)

// stagedCopy is one .ipa on its way to, or on, a device.
type stagedCopy struct {
	appPath string
	stamp   string // the .ipa's size and modification time when the copy began
	remote  string
	stop    chan struct{} // closed when nobody wants the copy any more
	done    chan struct{} // closed when the copy has ended
	err     error         // set before done is closed
}

var (
	stagedMu      sync.Mutex
	stagedAllowed = map[string]bool{} // by UDID, as the maps below
	stagedCopies  = map[string]*stagedCopy{}
	stagedSwept   = map[string]bool{}
	stagedFails   = map[string]int{} // failures in a row
	stagedSerial  int
)

// Variables so tests can replace them.
var (
	stagePush    = pushWithAFC
	stageRemove  = removeWithAFC
	stageSweep   = sweepWithAFC
	stageInstall = installFromStaging
	// releaseTimeout bounds ReleaseStaged, which a run waits for as it ends or
	// is interrupted.
	releaseTimeout = 10 * time.Second
)

// AllowStaging lets installs on the device be staged, when the switch asks for
// it, until ReleaseStaged.
func AllowStaging(udid string) {
	stagedMu.Lock()
	defer stagedMu.Unlock()
	stagedAllowed[udid] = true
}

func stagingAllowed(udid string) bool {
	stagedMu.Lock()
	defer stagedMu.Unlock()
	return stagedAllowed[udid]
}

func stagedWanted(udid, appPath string) bool {
	if os.Getenv(stagedEnv) == "" || !strings.EqualFold(filepath.Ext(appPath), ".ipa") {
		return false
	}
	if !stagingAllowed(udid) {
		logger.Info("%s is set, but this driver does not stage installs", stagedEnv)
		return false
	}
	return true
}

func fileStamp(appPath string) (string, error) {
	fi, err := os.Stat(appPath)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d-%d", fi.Size(), fi.ModTime().UnixNano()), nil
}

// startCopy begins sending appPath to the device and records it as that
// device's staged copy.
func startCopy(udid, appPath, stamp string) *stagedCopy {
	stagedMu.Lock()
	stagedSerial++
	c := &stagedCopy{
		appPath: appPath,
		stamp:   stamp,
		remote:  path.Join(stagingDir, fmt.Sprintf("%s%d-%d.ipa", stagingPrefix, os.Getpid(), stagedSerial)),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	stagedCopies[udid] = c
	sweep := !stagedSwept[udid]
	stagedSwept[udid] = true
	stagedMu.Unlock()
	go func() {
		defer close(c.done)
		if sweep {
			// Copies an earlier, killed run left behind.
			if err := stageSweep(udid, c.stop); err != nil {
				logger.Debug("staged install: sweep of old copies: %v", err)
			}
		}
		c.err = stagePush(udid, c.appPath, c.remote, c.stop)
	}()
	return c
}

// takeCopy returns the device's staged copy of appPath, or starts one. The copy
// is the caller's from then on: no other install will use it.
func takeCopy(udid, appPath, stamp string) *stagedCopy {
	stagedMu.Lock()
	c := stagedCopies[udid]
	delete(stagedCopies, udid)
	stagedMu.Unlock()
	if c != nil {
		if c.appPath == appPath && c.stamp == stamp {
			return c
		}
		// Another app, or the file changed since: that copy is no use.
		discard(udid, c)
	}
	c = startCopy(udid, appPath, stamp)
	stagedMu.Lock()
	delete(stagedCopies, udid)
	stagedMu.Unlock()
	return c
}

// discard ends a copy the caller owns, on its way or not, and removes it.
func discard(udid string, c *stagedCopy) {
	close(c.stop)
	<-c.done
	if err := stageRemove(udid, c.remote); err != nil {
		logger.Debug("staged install: remove %s: %v", c.remote, err)
	}
}

// installStaged installs appPath from a staged copy and starts sending the next.
func installStaged(udid, appPath string) error {
	stamp, err := fileStamp(appPath)
	if err != nil {
		return err
	}
	c := takeCopy(udid, appPath, stamp)
	<-c.done
	if c.err != nil {
		_ = stageRemove(udid, c.remote)
		return fmt.Errorf("copy to the device: %w", c.err)
	}
	if err := stageInstall(udid, c.remote); err != nil {
		_ = stageRemove(udid, c.remote)
		return fmt.Errorf("install from %s: %w", c.remote, err)
	}
	if stagingAllowed(udid) { // not once the run has let go of the device
		startCopy(udid, appPath, stamp)
	}
	return nil
}

// ReleaseStaged ends what AllowStaging began: it stops a copy still on its way
// and removes the one waiting for an install that will not come. It gives up
// after releaseTimeout, and the next staged run removes what is left.
func ReleaseStaged(udid string) {
	stagedMu.Lock()
	c := stagedCopies[udid]
	delete(stagedCopies, udid)
	delete(stagedAllowed, udid)
	stagedMu.Unlock()
	if c == nil {
		return
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		discard(udid, c)
	}()
	select {
	case <-gone:
	case <-time.After(releaseTimeout):
		logger.Warn("staged install: %s was not removed from the device within %v", c.remote, releaseTimeout)
	}
}

// withAFC runs call on a connection to the device's file service, under
// withTimeout. Closing stop closes the connection, which ends call.
func withAFC(udid string, stop <-chan struct{}, call func(c *afc.Client) error) error {
	entry, err := goios.GetDevice(udid)
	if err != nil {
		return fmt.Errorf("device %s not found: %w", udid, err)
	}
	c, err := afc.New(entry)
	if err != nil {
		return fmt.Errorf("connect to the file service: %w", err)
	}
	var once sync.Once
	closeOnce := func() { once.Do(func() { _ = c.Close() }) }
	defer closeOnce()
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-stop:
			closeOnce()
		case <-ended:
		}
	}()
	return withTimeout(func() error { return call(c) }, closeOnce)
}

func pushWithAFC(udid, appPath, remote string, stop <-chan struct{}) error {
	return withAFC(udid, stop, func(c *afc.Client) error {
		src, err := os.Open(appPath)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		_ = c.MkDir(stagingDir) // there already, except on a device never installed to
		dst, err := c.Open(remote, afc.WRITE_ONLY_CREATE_TRUNC)
		if err != nil {
			return err
		}
		buf := make([]byte, stagingChunk)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					_ = dst.Close()
					return werr
				}
			}
			if rerr == io.EOF {
				return dst.Close()
			}
			if rerr != nil {
				_ = dst.Close()
				return rerr
			}
		}
	})
}

func removeWithAFC(udid, remote string) error {
	return withAFC(udid, nil, func(c *afc.Client) error { return c.Remove(remote) })
}

func sweepWithAFC(udid string, stop <-chan struct{}) error {
	return withAFC(udid, stop, func(c *afc.Client) error {
		names, err := c.List(stagingDir)
		if err != nil {
			return err
		}
		var errs []error
		for _, n := range names {
			if strings.HasPrefix(n, stagingPrefix) && strings.HasSuffix(n, ".ipa") {
				errs = append(errs, c.Remove(path.Join(stagingDir, n)))
			}
		}
		return errors.Join(errs...)
	})
}

// installFromStaging asks the installation proxy to install the staged .ipa and
// waits until it says the install is complete.
func installFromStaging(udid, remote string) error {
	entry, err := goios.GetDevice(udid)
	if err != nil {
		return fmt.Errorf("device %s not found: %w", udid, err)
	}
	conn, err := goios.ConnectToService(entry, "com.apple.mobile.installation_proxy")
	if err != nil {
		return fmt.Errorf("connect to the installation proxy: %w", err)
	}
	return runClosing(func() error {
		codec := goios.NewPlistCodec()
		msg, err := codec.Encode(map[string]interface{}{
			"Command":       "Install",
			"PackagePath":   remote,
			"ClientOptions": map[string]interface{}{"PackageType": "Developer"},
		})
		if err != nil {
			return err
		}
		if err := conn.Send(msg); err != nil {
			return err
		}
		for {
			raw, err := codec.Decode(conn.Reader())
			if err != nil {
				return err
			}
			answer, err := goios.ParsePlist(raw)
			if err != nil {
				return err
			}
			if done, err := installAnswer(answer); done || err != nil {
				return err
			}
		}
	}, func() { _ = conn.Close() })
}

// installAnswer reads one message of the installation proxy's progress.
func installAnswer(m map[string]interface{}) (done bool, err error) {
	if e, ok := m["Error"]; ok {
		if d, ok := m["ErrorDescription"]; ok {
			return false, fmt.Errorf("%v: %v", e, d)
		}
		return false, fmt.Errorf("%v", e)
	}
	return m["Status"] == "Complete", nil
}

func stagedGivenUp(udid string) bool {
	stagedMu.Lock()
	defer stagedMu.Unlock()
	return stagedFails[udid] >= stagedMaxFailures
}

// countStaged records how a staged install ended and reports whether the device
// has now had its last one in this run.
func countStaged(udid string, err error) (givenUp bool) {
	stagedMu.Lock()
	defer stagedMu.Unlock()
	if err == nil {
		stagedFails[udid] = 0
		return false
	}
	stagedFails[udid]++
	return stagedFails[udid] >= stagedMaxFailures
}

// stagedOrZipconduit is the go-ios install: staged when asked for, and the zip
// conduit otherwise or when staging fails.
func stagedOrZipconduit(udid, appPath string) error {
	if stagedWanted(udid, appPath) && !stagedGivenUp(udid) {
		start := time.Now()
		err := installStaged(udid, appPath)
		givenUp := countStaged(udid, err)
		if err == nil {
			logger.Info("staged install of %s took %v", filepath.Base(appPath), time.Since(start).Round(time.Millisecond))
			return nil
		}
		logger.Warn("staged install failed, sending the app through the zip conduit: %v", err)
		if givenUp {
			logger.Warn("staged installs are off for the rest of this run: %d in a row failed", stagedMaxFailures)
		}
	}
	return zipconduitInstall(udid, appPath)
}
