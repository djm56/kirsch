package policy

import (
	"errors"
	"testing"
)

// shellCases are first argv elements, each paired with whether isShell must
// report a shell. The non-shell rows are the controls: they share the shape of
// the shell rows (bare, absolute, mixed case) but are not shells, so a test
// that passes only because everything matches would fail on them.
var shellCases = []struct {
	name  string
	first string
	want  bool
}{
	{"lower case bash", "bash", true},
	{"upper case BASH", "BASH", true},
	{"mixed case Zsh", "Zsh", true},
	{"mixed case Sh", "Sh", true},
	{"ksh", "ksh", true},
	{"fish", "fish", true},
	{"csh", "csh", true},
	{"tcsh", "tcsh", true},
	{"mixed case Ksh", "Ksh", true},
	{"mixed case FISH", "FISH", true},
	{"mixed case Csh", "Csh", true},
	{"mixed case TCSH", "TCSH", true},
	{"mixed case ENV runner", "ENV", true},
	{"mixed case xArgs runner", "xArgs", true},
	{"absolute path mixed case", "/Bin/BASH", true},
	{"absolute path lower case fish", "/usr/local/bin/fish", true},
	// One row per name in shellNames not covered above, written out so
	// removing a name from shellNames fails its row.
	{"ash", "ash", true},
	{"dash", "dash", true},
	{"nohup", "nohup", true},
	{"rbash", "rbash", true},
	{"mksh", "mksh", true},
	{"pdksh", "pdksh", true},
	{"oksh", "oksh", true},
	{"loksh", "loksh", true},
	{"rzsh", "rzsh", true},
	{"yash", "yash", true},
	{"posh", "posh", true},
	{"hush", "hush", true},
	{"elvish", "elvish", true},
	{"nu", "nu", true},
	{"pwsh", "pwsh", true},
	{"powershell", "powershell", true},
	{"xonsh", "xonsh", true},
	{"osh", "osh", true},
	{"ysh", "ysh", true},
	{"busybox", "busybox", true},
	{"toybox", "toybox", true},
	{"timeout", "timeout", true},
	{"gtimeout", "gtimeout", true},
	{"nice", "nice", true},
	{"gnice", "gnice", true},
	{"exec", "exec", true},
	{"command", "command", true},
	{"setsid", "setsid", true},
	{"setpriv", "setpriv", true},
	{"sudo", "sudo", true},
	{"doas", "doas", true},
	{"su", "su", true},
	{"runuser", "runuser", true},
	{"pkexec", "pkexec", true},
	{"stdbuf", "stdbuf", true},
	{"gstdbuf", "gstdbuf", true},
	{"chroot", "chroot", true},
	{"gchroot", "gchroot", true},
	{"unshare", "unshare", true},
	{"nsenter", "nsenter", true},
	{"ionice", "ionice", true},
	{"taskset", "taskset", true},
	{"chrt", "chrt", true},
	{"time", "time", true},
	{"gtime", "gtime", true},
	{"flock", "flock", true},
	{"watch", "watch", true},
	{"script", "script", true},
	{"arch", "arch", true},
	{"caffeinate", "caffeinate", true},
	{"sandbox-exec", "sandbox-exec", true},
	{"genv", "genv", true},
	{"gxargs", "gxargs", true},
	{"gnohup", "gnohup", true},
	{"xcrun", "xcrun", true},
	{"tmux", "tmux", true},
	{"screen", "screen", true},
	{"parallel", "parallel", true},
	{"strace", "strace", true},
	{"expect", "expect", true},
	{"ssh", "ssh", true},
	{"control: ssh-keygen", "ssh-keygen", false},
	{"control: screencapture", "screencapture", false},
	{"absolute path sudo", "/usr/bin/sudo", true},
	{"mixed case BusyBox", "BusyBox", true},
	// Spellings APFS resolves to a real shell or runner by full Unicode case
	// folding. Probed on APFS on 2026-11-27: Kelvin-sign ksh, baſh, ﬁsh and
	// ﬆdbuf each had the same inode as ksh, bash, fish and stdbuf in a scratch
	// folder, and /bin/baſh, /bin/Ksh and /usr/bin/ﬆdbuf ran bash, ksh and
	// stdbuf. strings.ToLower folds only the Kelvin sign; ASCII-only folding
	// none of them.
	{"Kelvin sign for K in ksh", "\u212ash", true},
	{"long s in bash", "ba\u017fh", true},
	{"fi ligature in fish", "\ufb01sh", true},
	{"st ligature in stdbuf", "\ufb06dbuf", true},
	{"upper long s in BASH", "BA\u017fH", true},
	{"control: BAKSH", "BAKSH", false},
	{"control: dotted capital I", "\u0130sh", false},
	{"control: fullwidth f in fish", "\uff46ish", false},
	{"control: bashful", "bashful", false},
	{"control: bash with suffix", "bash.sh", false},
	{"control: shell word inside a name", "mksh2", false},
	{"control: ls", "ls", false},
	{"control: absolute non-shell", "/usr/bin/Make", false},
}

// TestIsShellFoldsCaseAndCoversMoreShells calls isShell directly on each case.
func TestIsShellFoldsCaseAndCoversMoreShells(t *testing.T) {
	for _, tc := range shellCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isShell([]string{tc.first, "arg"}); got != tc.want {
				t.Errorf("isShell(%q) = %v, want %v", tc.first, got, tc.want)
			}
		})
	}
}

// TestShellCaseAndNamesThroughEntryPoints drives the three callers of isShell
// with each case: ForCommand (built with approval for commands off, so only a
// shell asks and every other command is allowed), Grant and ParseAllow. A shell
// must ask, be refused a grant and be refused as an allow entry; a control must
// be allowed, not refused as a shell, and accepted as an entry.
func TestShellCaseAndNamesThroughEntryPoints(t *testing.T) {
	for _, tc := range shellCases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, false)

			// ForCommand: approval for commands is off, so only a shell asks.
			got, _ := p.ForCommand([]string{tc.first, "arg"})
			if tc.want && got != DecisionAskUser {
				t.Errorf("ForCommand(%q) = %v, want DecisionAskUser", tc.first, got)
			}
			if !tc.want && got != DecisionAllow {
				t.Errorf("ForCommand(%q) = %v, want DecisionAllow (not a shell, approval off)", tc.first, got)
			}

			// Grant: a shell is ErrShellGrantForbidden, anything else is not.
			err := p.Grant(OperationCommand, []string{tc.first})
			if tc.want && !errors.Is(err, ErrShellGrantForbidden) {
				t.Errorf("Grant(%q) = %v, want ErrShellGrantForbidden", tc.first, err)
			}
			if !tc.want && errors.Is(err, ErrShellGrantForbidden) {
				t.Errorf("Grant(%q) = %v, but it is not a shell", tc.first, err)
			}

			// ParseAllow: a shell is refused with refuseShell, anything else
			// is accepted.
			accepted, refused := ParseAllow([]string{tc.first + " *"})
			if tc.want && (len(accepted) != 0 || len(refused) != 1 || refused[0].Reason != refuseShell) {
				t.Errorf("ParseAllow(%q) accepted %v refused %v, want one refuseShell", tc.first, accepted, refused)
			}
			if !tc.want && (len(accepted) != 1 || len(refused) != 0) {
				t.Errorf("ParseAllow(%q) accepted %v refused %v, want it accepted", tc.first, accepted, refused)
			}
		})
	}
}

// TestShellNamesAreFoldedASCII: every name in shellNames is made of ASCII
// lower-case letters, digits and hyphens, and is its own shellKey, so isShell,
// which looks up shellKey of the base name, can match it, and shellKey's
// docblock reason for applying no normalisation holds. The control is that
// shellKey does change an upper-case name, so the comparison is not vacuous.
func TestShellNamesAreFoldedASCII(t *testing.T) {
	for name := range shellNames {
		for i := 0; i < len(name); i++ {
			c := name[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				t.Errorf("shellNames entry %q has %q, not a lower-case ASCII letter, digit or hyphen", name, c)
				break
			}
		}
		if got := shellKey(name); got != name {
			t.Errorf("shellNames entry %q folds to %q; store the folded form", name, got)
		}
	}
	if shellKey("BASH") != "bash" {
		t.Errorf("control: shellKey(%q) = %q, want %q", "BASH", shellKey("BASH"), "bash")
	}
}
