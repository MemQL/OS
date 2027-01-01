package cockpit

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// asWindows has a PowerShell on any system take this one for a Windows: what the
// script reads of it is in stand-ins of the same names. A program needs to be
// allowed to run elsewhere, and the test's certificate is nobody's.
const asWindows = `
$env:OS = 'Windows_NT'
# A company may have it on another disk than the person's own folder.
Set-Variable HOME 'H:\' -Force
$itsBuild = '26100'; $itsProcessor = 'AMD64'; $itsLevel = 'S-1-16-8192'; $itsGuard = 0
function Get-ItemProperty([string] $Path, $ErrorAction) {
    switch -Wildcard ($Path) {
        '*\CurrentVersion' { [pscustomobject] @{ CurrentBuildNumber = $itsBuild } }
        '*\Environment' { [pscustomobject] @{ PROCESSOR_ARCHITECTURE = $itsProcessor } }
        '*\CI\Policy' { [pscustomobject] @{ VerifiedAndReputablePolicyState = $itsGuard } }
    }
}
function whoami.exe { "Mandatory Label\Medium  Label  $itsLevel" }
function Invoke-RestMethod { Microsoft.PowerShell.Utility\Invoke-RestMethod -SkipCertificateCheck @args }
function Invoke-WebRequest {
    Microsoft.PowerShell.Utility\Invoke-WebRequest -SkipCertificateCheck @args
    chmod +x $args[$args.IndexOf('-OutFile') + 1]
}
`

// powershell is the program to test with, which only Windows has by itself.
func powershell(t *testing.T) string {
	t.Helper()
	for _, name := range []string{os.Getenv("MEMQL_TEST_POWERSHELL"), "pwsh"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("needs PowerShell: MEMQL_TEST_POWERSHELL says where one is")
	return ""
}

// atWindows runs the command of the page in a PowerShell, after change.
func (v *visitor) atWindows(change, command string) string {
	v.t.Helper()
	cmd := exec.Command(powershell(v.t), "-NoProfile", "-NonInteractive", "-Command", asWindows+change+"\n"+command+"\nWrite-Host 'the window is still open'")
	cmd.Env = append(v.env, "USERPROFILE="+v.home, "NO_COLOR=1", "POWERSHELL_TELEMETRY_OPTOUT=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		v.t.Fatalf("%v\n%s", err, out)
	}
	said, open := strings.CutSuffix(string(out), "the window is still open\n")
	if !open {
		v.t.Errorf("the script closed the window: %s", said)
	}
	return said
}

func TestTheWindowsCommandInstallsAndConnects(t *testing.T) {
	v := aVisitor(t, theProgram)
	command, site := CommandFor(v.origin, contract.Windows), strings.TrimPrefix(v.origin, "https://")
	want := "Getting MemQL Cockpit from " + site + "\nInstalled in .memql-cockpit in your own folder, for you only.\n\nconnecting\n"
	if said := v.atWindows("", command); said != want {
		t.Fatalf("%s\nwant\n%s", said, want)
	}
	if asked := v.heard(); !slices.Equal(asked, []string{"GET /fleet/cockpit/windows", "GET /fleet/cockpit/program/windows-amd64"}) || v.read("started") != "connect "+v.origin+"\n" {
		t.Errorf("it asked for %q and started %q", asked, v.read("started"))
	}
	bin := filepath.Join(v.home, ".memql-cockpit/bin")
	if files, _ := os.ReadDir(filepath.Dir(bin)); len(files) != 1 {
		t.Error("it left", files)
	}
	// Again, with something added to the command.
	if said := v.atWindows("", `& ([scriptblock]::Create((irm `+v.origin+`/fleet/cockpit/windows))) --name 'Studio PC'`); said != "MemQL Cockpit is installed already.\n\nconnecting\n" {
		t.Error("a second time:", said)
	}
	if !strings.HasSuffix(v.read("started"), "connect "+v.origin+" --name Studio PC\n") {
		t.Error("what is added to the command is lost", v.read("started"))
	}
	// A newer one takes the place of the old one, which may still run.
	if err := os.WriteFile(filepath.Join(bin, "memql-cockpit.exe"), []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	v.heard()
	v.atWindows("$itsProcessor = 'ARM64'", command)
	files, _ := filepath.Glob(filepath.Join(bin, "*"))
	if v.read(".memql-cockpit/bin/memql-cockpit.exe") != theProgram || len(files) != 2 || !slices.Contains(v.heard(), "GET /fleet/cockpit/program/windows-arm64") {
		t.Error("it has", files)
	}
}

func TestAWindowsThatCannotIsTold(t *testing.T) {
	for change, says := range map[string]string{
		`$env:OS = ''`:                                 "This is not Windows.",
		`$itsBuild = '19044'`:                          "MemQL Cockpit needs Windows 11, or Windows 10 22H2.",
		`$itsProcessor = 'x86'`:                        "needs a 64-bit processor",
		`$itsLevel = 'S-1-16-12288'`:                   `Open PowerShell without "Run as administrator"`,
		`function Get-FileHash { @{ Hash = 'AB' } }`:   "is not the program that",
		`function Invoke-WebRequest { throw 'reset' }`: "The download did not arrive.",
		`function Invoke-WebRequest { }`:               "The download was taken away",
		`function New-Item { throw 'denied' }`:         "This cannot write to ",
		`$itsGuard = 1`:                                "Smart App Control, a protection of Windows",
	} {
		program := theProgram
		if strings.Contains(says, "Smart App Control") {
			program = doesNotStart
		}
		v := aVisitor(t, program)
		said := v.atWindows(change, CommandFor(v.origin, contract.Windows))
		if !strings.Contains(said, says) || !strings.HasSuffix(said, "Nothing was installed.\n") || strings.Contains(said, "memql:") || len(v.told) != 0 {
			t.Errorf("%s: %q, told %q", change, said, v.told)
		}
		if v.read("started") != "" || v.read(".memql-cockpit/bin/memql-cockpit.exe") != "" {
			t.Errorf("%s: something was installed or started", change)
		}
		if left, _ := filepath.Glob(filepath.Join(v.home, ".memql-cockpit", ".download*")); len(left) != 0 {
			t.Errorf("%s: it left %q", change, left)
		}
	}
}

const doesNotStart = "#!/bin/sh\nexit 3\n"

func TestTroubleOfTheWindowsScriptHasAReference(t *testing.T) {
	v := aVisitor(t, doesNotStart)
	command, site := CommandFor(v.origin, contract.Windows), strings.TrimPrefix(v.origin, "https://")
	said := v.atWindows("", command)
	want := "Getting MemQL Cockpit from " + site + "\nSomething went wrong on this computer. Nothing was installed.\nContact an administrator of " + site + " with this reference:\n  " + aReference + "\n"
	if said != want {
		t.Errorf("%s\nwant\n%s", said, want)
	}
	var report contract.Report
	if len(v.told) != 1 || json.Unmarshal([]byte(v.told[0]), &report) != nil || !report.Plain() || report.Step != contract.StepScript || report.System != contract.Windows ||
		report.Detail != "windows-amd64: it ended with 3" {
		t.Errorf("the instance was told %q", v.told)
	}
	v.mu.Lock()
	v.deaf = true
	v.mu.Unlock()
	if said := v.atWindows("", command); !strings.HasSuffix(said, "Nothing was installed.\n"+site+" could not be told of it. Run the command again in a while.\n") {
		t.Error(said)
	}
}

// A script that arrives in part does nothing at all.
func TestAWindowsScriptThatBreaksOffDoesNothing(t *testing.T) {
	v := aVisitor(t, theProgram)
	lines := strings.SplitAfter(windowsScript, "\n")
	var cuts []string
	for at := 12; at < len(lines)-2; at += 9 {
		cut := strings.ReplaceAll(strings.Join(lines[:at], ""), "'", "''")
		cuts = append(cuts, "try { iex '"+cut+"' } catch { }")
	}
	if said := v.atWindows("", strings.Join(cuts, "\n")); said != "" || len(v.heard()) != 0 || slices.ContainsFunc(v.has(), func(name string) bool { return strings.HasPrefix(name, ".memql") }) {
		t.Errorf("it said %q and made %q", said, v.has())
	}
}
