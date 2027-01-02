# Vyra Health's fork of maestro-runner

A fork of [devicelab-dev/maestro-runner](https://github.com/devicelab-dev/maestro-runner) with
patches for running Maestro flows on a **physical iPhone plugged into another machine**, and for
running them the way Maestro itself does. The Mac running Xcode controls the phone over the
network, and the phone's WebDriverAgent port is forwarded through the machine the phone is
plugged into.

## Branches and tags

- **`main`** is a copy of upstream `main`, brought up to date when a new build starts (§ A new
  build). Nothing is committed to it and nothing here reads it. A daily workflow used to sync it;
  vyra.6 dropped it, because its schedule never once ran in this fork and a build fetches upstream
  itself.
- **`v<base>-vyra.<n>`** tags are the builds we install. Each is an upstream base plus our
  patches, one commit each, so a tag's history is the patch series. The base is a release tag
  when the fixes we need are released, and an upstream `main` commit when they are not;
  `<base>` names it the way `git describe --tags` does. `v1.1.27-vyra.1` sits on the `v1.1.27`
  release, `v1.1.27-57-gc985a19-vyra.1` to `vyra.12` on upstream `main` at `c985a19`, 57
  commits later and not yet released, `v1.1.29-vyra.1` to `vyra.3` on the `v1.1.29`
  release, `v1.1.31-vyra.1` on the `v1.1.31` release, and `v1.1.32-vyra.1` to
  `vyra.4` (the current build) on the `v1.1.32` release. Tags are never moved.
- **`vyra`** (the default branch) holds the current build's tree. The Vyra Health org keeps
  every default branch linear and changed only through pull requests, so `vyra` is never
  rebased: it moves forward one pull request per build, whose one commit carries that build's
  tree. Read the patch series from the build's tag, not from `vyra`'s log.

## The patches

A patch that fixes a plain bug, or a difference from Maestro that nobody could want, is on by
default. One that changes how a run behaves is behind a switch: an environment variable, read
when it is used, that is on when it is set to anything. The ones shown with a value below take that
kind of value instead.

The `wda` patches act only on the WebDriverAgent driver. Since 1.1.28 upstream's default iOS
driver is its own DeviceLab agent, so a run that wants them passes `--driver wda`.

### For a physical iPhone

| Commit | Switch | What it does |
|---|---|---|
| `feat(wda): use an external forward for a physical device's WDA port` | `MAESTRO_WDA_EXTERNAL_FORWARD=1` | Skips the go-ios port forward and the "port already bound, device in use" checks, for a device whose WDA port something else already forwards to `127.0.0.1`. |
| `fix(ios): read a physical device's info through devicectl when go-ios cannot see it` | none | A device reached over the network is not on this machine's usbmuxd, so the run stopped at "get device info". Falls back to `xcrun devicectl device info details`. |
| `feat(wda): opt-in skip for clearKeychain on real iOS devices` | `MAESTRO_IOS_DEVICE_SKIP_CLEAR_KEYCHAIN=1` | Makes `clearKeychain` pass with a note on a real device, where it cannot work, so a suite shared with simulators runs unchanged. |
| `feat(wda): opt-in app whose screen is read while it is in front` | `MAESTRO_WDA_DEFAULT_ACTIVE_APP=<bundle id>` | Sets WebDriverAgent's `defaultActiveApplication`: while that app is in the foreground, lookups read its screen instead of the app under test's. The StoreKit payment sheet on iOS 27 is `com.apple.ServicesPaymentAngel`, a process of its own. Maestro reads whichever app is in the foreground. |
| `feat(wda): opt-in dismissal of a system alert that covers the app` | `MAESTRO_WDA_DISMISS_SYSTEM_ALERTS=1` | Looks once for an alert SpringBoard shows over the app, such as "FaceTime App Required", at the start of each flow and when a step fails to find its element, and at no other time. Lookups read only the app's view tree, so such an alert was invisible to the run and took every touch, in that flow and the flows after it. It is dismissed only with a button whose whole label is Cancel, Not Now, Close, Later, Dismiss, Remind Me Later or Ignore, and never when its text mentions trust, a password or passcode, an Apple ID or Apple Account, signing in, allowing, paying, buying, a purchase, subscribing, deleting, erasing, an update or an install, so permission prompts stay with the permission handling. One alert is let past that list: "Unable to Verify App", by its exact title and only when Cancel is its one button. iOS shows it when a freshly installed development build opens while the phone is offline, one copy per refused launch, and leaves every copy up once the phone is online again. Cancel closes the notice and trusts nothing; the copies behind it are closed in the same look, up to ten in all, and if one is still up after that the alert is reported as left alone. The failed step then runs once more. A flow dismisses at most three; each is a console warning and a `systemAlerts` entry in the flow's report and on the step's command, and an alert left alone is named in the step's error. WDA's alert monitor cannot do this, as it would tap Cancel on the app's own dialogs too: for the look WDA reads SpringBoard alone (`defaultActiveApplication`, `respectSystemAlerts`), no alert is read unless WDA reports SpringBoard as the app it reads, and the session goes back to the app under test afterwards, even when the look fails. The tap is a click on the alert's button, never WDA's `/alert/dismiss`, which taps whatever alert is up when it arrives: the alert is read again just before it and must keep its title, one class chain query must find exactly one such button on an alert of that title, and the click fails as a stale element if the alert has gone by then. |
| `feat(wda): opt-in reading of a system alert over the app, as Maestro reads it` | `MAESTRO_WDA_RESPECT_SYSTEM_ALERTS=1` | WebDriverAgent reads one app at a time, and a permission prompt the app raises, such as "“App” Would Like to Send You Notifications", is SpringBoard's: a flow that answers the prompt itself waited for its text until it timed out, with the prompt on the screen. With the switch every session is created with WDA's `respectSystemAlerts` on, so while the app under test is in front and SpringBoard shows an alert, lookups read SpringBoard, and the app again once the alert has gone. A `MAESTRO_WDA_DEFAULT_ACTIVE_APP` in the foreground still comes first. While such an alert is up the app's own elements cannot be found, as the alert covers them, so the switch is for flows that answer the prompts themselves. The system-alert check (`MAESTRO_WDA_DISMISS_SYSTEM_ALERTS`) puts the setting back as the switch left it. |
| `feat(iosinstall): opt-in staged installs, the next copy sent while the flow runs` | `MAESTRO_RUNNER_IOS_STAGED_INSTALL=1` | `clearState` on a real device installs the app again, and most of that time is go-ios sending it unpacked. With the switch an `.ipa` is sent as it is, still compressed, to the device's `PublicStaging` folder and installed from there by the installation proxy, and the next copy is sent in the background while the flow runs. It is the same full install: the app's data, permissions and app groups go as before. Anything that goes wrong with a staged copy is logged and the install is done the usual way; after two failures in a row the rest of the run is not staged. The run removes its last copy when it is done, or when its setup fails; a run that was killed, or stopped in the middle of an install, can leave one, which the next staged run removes. Only the `wda` driver stages: under the DeviceLab agent the app opened right after a staged install never started, so that driver ignores the switch. |
| `feat(wda): opt-in limit for the wait for a still screen` | `MAESTRO_WDA_SETTLE_LIMIT_MS=<ms>` | Before an action that follows one that moved the screen, and after each scroll of `scrollUntilVisible`, the driver waits until two screenshots in a row are identical, at most 3 s. A screen that never stops changing, such as one with a looping animation, costs all of that before every action. With the switch the wait gives up after that many milliseconds and the action goes ahead. The settles `MAESTRO_WDA_SETTLE` adds use the same limit. Two screenshots are always compared, however short the limit. The wait after a flow's own `swipe` or `scroll` keeps its 3 s: a picker wheel takes about 2 s to come to rest and has no new value until then, so a tap on Done at 1 s saved the old one. So does the wait after typed text: in a full run at 1 s, 7 of the 51 taps that came straight after typing went out before the screen was still, where at 3 s none did. A `scrollUntilVisible` list that is still coasting when the wait gives up is read and tapped in motion, so a short limit goes with `MAESTRO_WDA_TIMED_SWIPE=1`, whose finger rests before it lifts. A value that is not a whole number above 0 leaves the 3 s. A tap's own `waitToSettleTimeoutMs`, the wait after an app is brought back and `waitForAnimationToEnd` keep their limits. |

### Maestro's behaviour, on by default

| Commit | What it does |
|---|---|
| `fix(wda): a swipe's start and end without % are points, as in Maestro` | `start: "100, 500"` was read as 100% and 500% of the screen. |
| `fix(wda): a lookup looks at the screen once, whatever time is left` | Maestro always makes one attempt; the lookup checked its deadline first, so a condition with no budget left could be judged without a look. |
| `refactor(wda): name the swipe clamp after Maestro's coerceIn` | A rename. |
| `feat(telemetry): no usage event unless MAESTRO_RUNNER_TELEMETRY is set` | Since 1.1.29 upstream's `test` sends one anonymous usage event per run to devicelab by default. Vyra has no agreement with that endpoint, so the fork sends nothing unless `MAESTRO_RUNNER_TELEMETRY` is set; `DO_NOT_TRACK` and `MAESTRO_RUNNER_NO_TELEMETRY` still turn it off. |

Upstream has these since 1.1.29, so the series no longer carries them: a script file run as
written, launchApp stopping a running app first, a read or lookup sent again when its connection
drops, eight kept connections, retry's maxRetries counting retries, onFlowComplete failing the
flow, a subflow's env keys removed when it ends, `when: true:` and `assertTrue` truthiness, a
script's http call getting 5 minutes, checked selectors, notVisible needing a real miss (all
twelve sent from here, § Proposed upstream), and scrollUntilVisible's centerElement and one page
source a pass, which upstream wrote itself. Upstream 1.1.29 also gives every `when:` and `while:`
check Maestro's budget by default, so the condition half of `MAESTRO_PARITY_TIMEOUTS` went too
(below). Upstream's budget never drops below 1 s; ours went down to 1 ms, which with the
look-once fix meant a single look.

Upstream has these since 1.1.31 (1.1.30's release was withdrawn), so the series dropped them too:
the focused field read back after typing, the pre-session scan of `retry` and `repeat`, the 3 s
long press, `copyTextFrom` never copying a failed read, `clearState` on a real device without
Xcode, launching again after a reinstall, the hosted-frames correction (still behind
`MAESTRO_WDA_HOSTED_FRAMES`, web views left alone), and attaching to a running WebDriverAgent,
which is now `--wda-url` or `MAESTRO_WDA_URL`. `MAESTRO_WDA_ATTACH` is gone.
`MAESTRO_WDA_PERMISSION_ALERTS_ONLY` is gone too: upstream's automatic answer now taps only a
permission prompt's own buttons, never an in-app alert's. It no longer taps a prompt's "OK".

Upstream has these since 1.1.32, so the series dropped them too: a launch environment for every
launch (now `--launch-env NAME=value`, repeatable; `MAESTRO_WDA_LAUNCH_ENV` is gone), a flow file
made only of `runFlow` steps run as one flow (now the default; `MAESTRO_NO_SUITE_EXPANSION` is
gone), the crash-loop latch ending with its flow, and tap options that cost no page source.
Two halves of ours went with them. A dropped connection on a launch counts towards the latch
again, as upstream wants (its issue 38). `retryTapIfNoChange: true` compares page sources again,
not screenshots; no Vyra flow sets it.

Upstream's version of the read-back retypes only when a character was dropped. With
`MAESTRO_STRICT_TYPING` ours also retypes when the keyboard added one.

### Maestro's behaviour, behind a switch

| Switch | Commits | What it does |
|---|---|---|
| `MAESTRO_STRICT_TYPING=1` | `feat(core): opt-in retype when a field holds more than was typed`, `feat(core): strict typing reads a field back once it holds still`, `fix(core): strict typing waits long enough for the keyboard's late character`, `fix(core): strict typing does not wait on a field it cannot read` | The typing read-back waits for the field to hold still (reads 1.2 s apart, at most 3 s), then retypes once a field that holds more than was typed. A real iPhone's keyboard sometimes adds a character, such as a second `@` about a second after an email. A field that cannot be read back, such as a code box that hands focus on, is not waited on. |
| `MAESTRO_WDA_TIMED_SWIPE=1` | `feat(wda): opt-in timed swipes, so a short swipe is a fling`, four `feat(wda): with timed swipes, …` commits, `feat(wda): a timed swipe moves in 100 ms and rests for its duration, as Maestro's does` | Swipe, scroll and scrollUntilVisible become Maestro's pointer gesture: the finger moves to the end in 100 ms and rests there for the duration before it lifts (Maestro's EventRecord). Durations and points are Maestro's: 400 ms by default, from an element's center to the screen's edge, `scroll` from the middle in 333 ms, scrollUntilVisible 40% of the screen. Since 1.1.29 upstream's own swipe is the same gesture, resting 100 ms when no duration is given, with upstream's points; the switch adds Maestro's durations and points. |
| `MAESTRO_PARITY_TIMEOUTS=1` | `feat(wda): opt-in Maestro lookup timeouts` | Lookups wait Maestro's 17 s (7 s when optional); `assertNotVisible` 17 s instead of 5. An explicit timeout still wins. A `when:` or `while:` visibility check gets 7 s minus the time since the last step that changed the device (at least 1 s) without the switch: upstream does that since 1.1.29. |
| `MAESTRO_STRICT_SELECTORS=1` | `feat(wda): opt-in strict text selectors, …`, `… strict id selectors, …`, `… strict tapOn, …`, `… strict visibility, …`, `… strict relative selectors and ties, …`, `… strict size selectors, …`, `fix(wda): strict selectors answer permission prompts too` | Selectors mean what they mean in Maestro. A text is a case-insensitive regex that must match the whole of the text, value or label, not a substring (`'Resend code'` no longer matches "Resend code in 0:42"). An id matches the whole identifier. A key-named `tapOn` never presses the key. An element counts as on screen when 10% of it is. `below:` and the rest compare with any anchor, the deepest match in tree order wins, and the element itself is tapped. A size has no tolerance unless one is given. A lookup that finds nothing in the app still looks at an open permission prompt, as upstream's does, but a button must match by its whole label. |
| `MAESTRO_WDA_SETTLE=1` | `feat(wda): opt-in screen settle, the way Maestro waits on iOS` | Before and after the steps Maestro waits around, waits until two screenshots in a row are identical (at most 3 s), and after a swipe or scroll re-reads an element's position until it holds still before tapping it. Without it, upstream (since 1.1.29) settles the same way only before an action that follows a tap, swipe, scroll or launch. |
| `MAESTRO_WDA_COORDINATE_TAP=1` | `feat(wda): opt-in element taps as Maestro's 100 ms touch` | An element tap is a 100 ms W3C touch at the center of the element's bounds, as in Maestro, with no focus check on a text field and no element click after it. Without it, upstream (since 1.1.29) taps the same point with WDA's coordinate tap, whose hold XCTest decides, and falls back to XCUITest's element click. |

## Testing

`go test ./...` is **not** only unit tests. `pkg/device` drives the first device `adb devices`
lists (it removes every adb forward on it and installs and uninstalls Appium's settings and
UIAutomator2 APKs), `pkg/simulator` creates and deletes a simulator, `pkg/emulator` can stop an
emulator, and `pkg/cli`'s `TestCheckVisibleDevicesNeverErrors` asks usbmuxd for devices. On a
machine with devices attached, run the packages you touched, or the rest behind stubs:

```bash
mkdir -p /tmp/devshim
for t in adb xcrun xcodebuild devicectl simctl ios idevice_id ideviceinfo iproxy emulator avdmanager sdkmanager; do
  printf '#!/bin/sh\nexit 1\n' >"/tmp/devshim/$t"; chmod +x "/tmp/devshim/$t"
done
go list ./... | grep -v -E '/pkg/(device|simulator|emulator)$' \
  | PATH="/tmp/devshim:$PATH" xargs go test -skip TestCheckVisibleDevicesNeverErrors
```

`pkg/driver/devicelab_ios_legacy`'s `TestExtractSurvivesExistingPartialSlot` fails on a Mac on
upstream's `v1.1.32` as well, about one run in 30. `pkg/driver/mock`'s
`TestExecute_SuccessTapStep` fails now and then on upstream as well: it
expects a mock tap to take measurable time.

## Building

From a checkout of a `v*-vyra.*` tag (Go 1.25 or later), so the binary names its commit:

```bash
M=github.com/devicelab-dev/maestro-runner/pkg/cli
V=1.1.32+vyra.4  # the tag without its leading v, with + before "vyra"
go build -trimpath -o bin/maestro-runner \
  -ldflags "-s -w -X $M.Version=$V -X $M.Commit=$(git rev-parse --short HEAD) -X $M.BuildDate=$(date -u +%F)" .
```

The binary looks for its drivers in `<home>/drivers`, where `<home>` is the directory above
`bin/`, or `$MAESTRO_RUNNER_HOME`. So either run it from the checkout, or install `bin/` and
`drivers/` side by side.

## A new build

**When.** A build moves to a new upstream base when upstream releases, not on every commit to
upstream `main`. Vyra Health's meta repo has a weekly watch on the night's pin
(`bin/vyra-tool-pin-check`, tool `maestro-runner`): it files a notice the first Monday a release
lands past our base, and goes red once the pin has been behind for more than 60 days or three
minor lines. Rebase onto the release tag. An upstream `main` commit is a base only when a fix we
need is not released yet, as it was for vyra.1 to vyra.12.

A new upstream base, a new patch, or both, start from the current build's tag:

```bash
git fetch upstream --tags && git fetch origin --tags
gh repo sync vyrahealth/maestro-runner --branch main    # main catches up with upstream
git switch -c series/v1.1.33 v1.1.32-vyra.4
git rebase --onto v1.1.33 v1.1.32     # v1.1.32: the base the series sits on now
# add or drop patches here, one commit each
# test it as Testing, above, says: not a bare go test ./...
git tag -a v1.1.33-vyra.1 -m "..." && git push origin v1.1.33-vyra.1
```

Leave out every patch upstream now has (§ Proposed upstream). After the rebase, `git cherry -v
v1.1.33 HEAD` marks with `-` a patch whose change upstream already carries; one that upstream
took in another form needs reading, and usually conflicts.

Then `vyra` takes the new build's tree in one commit, through a pull request:

```bash
C=$(git commit-tree "v1.1.33-vyra.1^{tree}" -p origin/vyra -m "Build v1.1.33-vyra.1")
git push origin "${C}:refs/heads/build/v1.1.33-vyra.1"   # braces: zsh reads "$C:r" as a modifier
gh pr create --base vyra --head build/v1.1.33-vyra.1 --title "Build v1.1.33-vyra.1" --body "..."
```

Merge it with "Squash and merge", the only method the org allows. The commit's parent is `vyra`
itself, so the squash is that one commit again: the history stays linear and nothing is
rewritten.

## Proposed upstream

The aim is a fork with no patches, so that the night runs a plain upstream release (Vyra's
founder, 2026-12-22). Every patch goes upstream, or goes away because upstream or a setting on our
side does the job. Each proposal sits on upstream `main`, without this file, with a CHANGELOG
line. The pull requests are listed here as builds drop their patches.

Merged, and released in v1.1.29 (2026-10-15), so the series dropped them:

| Patch | Upstream pull request |
|---|---|
| `fix(wda): keep enough connections open for four requests at once` | [#181](https://github.com/devicelab-dev/maestro-runner/pull/181) |
| `fix(executor): retry's maxRetries counts retries, not attempts` | [#182](https://github.com/devicelab-dev/maestro-runner/pull/182) |
| `fix(wda): launchApp stops a running app first unless stopApp is false` | [#183](https://github.com/devicelab-dev/maestro-runner/pull/183) |
| `fix(wda): an element is not visible only when a lookup finds it absent` | [#184](https://github.com/devicelab-dev/maestro-runner/pull/184) |
| `fix(wda): checked selectors work on iOS` | [#185](https://github.com/devicelab-dev/maestro-runner/pull/185) |
| `fix(runscript): run a script file as written` | [#194](https://github.com/devicelab-dev/maestro-runner/pull/194) |
| `fix(executor): remove the env keys a runFlow or retry added when it ends` | [#195](https://github.com/devicelab-dev/maestro-runner/pull/195) |
| `fix(jsengine): give a script's http call Maestro's 5 minutes` | [#196](https://github.com/devicelab-dev/maestro-runner/pull/196) |
| `fix(wda): send a read or a lookup again when its connection drops` | [#197](https://github.com/devicelab-dev/maestro-runner/pull/197) |
| `fix(executor): read when: true: and assertTrue values as Maestro does` | [#198](https://github.com/devicelab-dev/maestro-runner/pull/198) |
| `fix(executor): run onFlowComplete before the result, and fail on it` | [#199](https://github.com/devicelab-dev/maestro-runner/pull/199) |
| (upstream's own unused helper, which kept its CI red) | [#200](https://github.com/devicelab-dev/maestro-runner/pull/200) |

Merged after that, and released in v1.1.31:

| Patch | Upstream pull request |
|---|---|
| (upstream's gofmt and Linux `plutil` test failures) | [#215](https://github.com/devicelab-dev/maestro-runner/pull/215) |
| `fix(executor): the pre-session scan finds a launchApp in retry and repeat` | [#216](https://github.com/devicelab-dev/maestro-runner/pull/216) |
| `fix(wda): clear a real device's app state without Xcode` | [#217](https://github.com/devicelab-dev/maestro-runner/pull/217) |
| `fix(wda): a long press holds 3 s, as Maestro's does on iOS` | [#218](https://github.com/devicelab-dev/maestro-runner/pull/218) |
| `fix(wda): read the focused field back after typing into it` | [#219](https://github.com/devicelab-dev/maestro-runner/pull/219) |
| `fix(wda): copyTextFrom never copies an empty string for a failed read` | [#220](https://github.com/devicelab-dev/maestro-runner/pull/220) |
| `feat(wda): opt-in attach to a WDA that is already running`, as `--wda-attach`, later `--wda-url` | [#224](https://github.com/devicelab-dev/maestro-runner/pull/224) |
| hosted frames: every lookup reads the page source | [#232](https://github.com/devicelab-dev/maestro-runner/pull/232) |

Merged after that, and released in v1.1.32:

| Patch | Upstream pull request |
|---|---|
| `fix(executor): tap options cost nothing on iOS unless the retry is on`, its settle half | [#312](https://github.com/devicelab-dev/maestro-runner/pull/312) |
| `fix(wda): the crash-loop latch ends with its flow, and ignores transport errors`, its first half | [#313](https://github.com/devicelab-dev/maestro-runner/pull/313) |
| `feat(wda): opt-in launch environment for every app launch`, as `--launch-env` | [#323](https://github.com/devicelab-dev/maestro-runner/pull/323) |
| `feat(executor): opt-in switch to run a runFlow-only flow as one flow`, upstream's own change | [#284](https://github.com/devicelab-dev/maestro-runner/pull/284) |

Open on 2026-12-30: [#311](https://github.com/devicelab-dev/maestro-runner/pull/311) (swipe points), [#314](https://github.com/devicelab-dev/maestro-runner/pull/314) (`optional` on `clearKeychain`), [#315](https://github.com/devicelab-dev/maestro-runner/pull/315)
(swipe defaults), [#316](https://github.com/devicelab-dev/maestro-runner/pull/316) (an added `@`) and [#318](https://github.com/devicelab-dev/maestro-runner/pull/318) (`--wda-setting`). Strict selectors and the
system-alert dismissal wait for an answer on
[issue 317](https://github.com/devicelab-dev/maestro-runner/issues/317).
