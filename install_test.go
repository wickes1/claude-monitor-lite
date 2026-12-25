package main

import (
	"encoding/xml"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// launchd runs exactly [binary, "start"] at login: any other argument is an
// unknown command, and a path that breaks the XML makes launchd ignore the file.
func TestRenderLaunchAgentArguments(t *testing.T) {
	for _, bin := range []string{"/opt/homebrew/bin/claude-monitor-lite", "/Users/a&b/bin/cml", `/x<y>'"z/cml`} {
		if got, want := programArguments(t, renderLaunchAgent(bin)), []string{bin, "start"}; !slices.Equal(got, want) {
			t.Errorf("ProgramArguments = %q, want %q", got, want)
		}
	}
}

// Without RunAtLoad nothing starts at login, and without AbandonProcessGroup
// launchd kills the daemon along with the launcher that forked it. KeepAlive
// would bring the monitor back after the user quits it, and an environment
// would tie it to one CLAUDE_CONFIG_DIR.
func TestRenderLaunchAgentKeys(t *testing.T) {
	out := renderLaunchAgent("/bin/cml")
	for _, want := range []string{"<string>" + launchAgentLabel + "</string>", "<key>RunAtLoad</key>\n\t<true/>", "<key>AbandonProcessGroup</key>\n\t<true/>"} {
		if !strings.Contains(out, want) {
			t.Errorf("plist is missing %q", want)
		}
	}
	for _, absent := range []string{"KeepAlive", "EnvironmentVariables"} {
		if strings.Contains(out, absent) {
			t.Errorf("plist must not set %s", absent)
		}
	}
}

// serviceTarget (used by bootout) and domainTarget (used by bootstrap) must
// address the same launchd domain, or install and uninstall would silently
// target different services. This pins gui/<uid> + the label wiring so a
// gui->user swap, dropped uid, trailing slash, or label drift fails the build.
func TestLaunchctlTargetsShareDomain(t *testing.T) {
	wantDomain := "gui/" + strconv.Itoa(os.Getuid())
	if got := domainTarget(); got != wantDomain {
		t.Errorf("domainTarget() = %q, want %q", got, wantDomain)
	}
	if got, want := serviceTarget(), domainTarget()+"/"+launchAgentLabel; got != want {
		t.Errorf("serviceTarget() = %q, want %q (must be domain + label)", got, want)
	}
}

// programArguments extracts the <string> entries inside the ProgramArguments
// <array> by walking the plist's XML tokens (the only <array> in the plist).
func programArguments(t *testing.T, plist string) []string {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(plist))
	var args []string
	inArray, capture := false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("plist not parseable: %v", err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "array":
				inArray = true
			case "string":
				if capture = inArray; capture {
					args = append(args, "")
				}
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "array":
				inArray = false
			case "string":
				capture = false
			}
		case xml.CharData:
			if capture {
				args[len(args)-1] += string(el)
			}
		}
	}
	return args
}
