package session

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/textsafe"
)

// The secrets in this file are built from fragments in code, never written as
// one literal, so the repository's secret scan has nothing to match and the
// rules are tested on the shapes they are meant to catch.

// keyAlphabet has 38 characters, and the step of 7 in keyBody is coprime with
// that, so the bodies are varied and no 8-character window is a run of one
// character (the padding the tests use).
const keyAlphabet = "Zq3Kx9Lm2Vb7Nc5Rt8Wy4Hd6Jf1Ps0GaEuIoQz"

// keyBody returns n key characters, starting at offset into the alphabet's
// cycle.
func keyBody(n, offset int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteByte(keyAlphabet[(offset+i*7)%len(keyAlphabet)])
	}
	return b.String()
}

// fakeToken builds a token-shaped string of total length n from a prefix split
// in two, so the prefix never appears whole in the source.
func fakeToken(p1, p2 string, n, offset int) string {
	prefix := p1 + p2
	return prefix + keyBody(n-len(prefix), offset)
}

// pemHeader builds a private key block's BEGIN line from fragments, so the
// header never appears whole in the source. kind is the words before "PRIVATE
// KEY", with their trailing space ("RSA ") or empty.
func pemHeader(kind string) string { return "-----" + "BEGIN " + kind + "PRIVATE KEY-----" }

// pemFooter builds the matching END line of pemHeader, from fragments for the
// same reason.
func pemFooter(kind string) string { return "-----" + "END " + kind + "PRIVATE KEY-----" }

// fragmentLeaked reports whether any n-character window of secret appears in
// out, the test for "no fragment of 8 or more characters".
func fragmentLeaked(out, secret string, n int) bool {
	for i := 0; i+n <= len(secret); i++ {
		if strings.Contains(out, secret[i:i+n]) {
			return true
		}
	}
	return false
}

// naiveOutput is the pipeline the design forbids: trim first, then clean and
// redact. It is the control that must leak.
func naiveOutput(s string) string {
	trimmed := trimOutput(s).Text
	out, _ := prepareText(trimmed, redactOptions{}, nil)
	return out
}

// naiveDiff is the same forbidden order for a diff: cut it first (no digest, so
// the marker is the redacted form), then clean and redact what is left.
func naiveDiff(s string) string {
	trimmed := trimDiff(s, "", newDiffBudget()).Text
	out, _ := prepareText(trimmed, redactOptions{}, nil)
	return out
}

// TestCleanExportText pins the cleaning of design 3.4 step 1.
func TestCleanExportText(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"plain text and newline and tab kept", "a\tb\nc", "a\tb\nc"},
		{"ansi sequence removed", "x\x1b[31mred\x1b[0my", "xredy"},
		{"crlf becomes lf", "a\r\nb", "a\nb"},
		{"lone cr replaced", "a\rb", "a·b"},
		{"nul replaced", "a\x00b", "a·b"},
		{"bidi override replaced", "a\u202eb", "a·b"},
		{"zero width space replaced", "a\u200bb", "a·b"},
		{"byte order mark replaced", "a\ufeffb", "a·b"},
		{"word joiner replaced", "a\u2060b", "a·b"},
		{"line separator replaced", "a\u2028b", "a·b"},
		{"paragraph separator replaced", "a\u2029b", "a·b"},
		{"tag character replaced", "a\U000e0041b", "a·b"},
		{"invalid utf-8 byte replaced", "a\xffb", "a·b"},
		{"ordinary unicode kept", "é€𝄞", "é€𝄞"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, shortened := cleanExportText(tc.in)
			if got != tc.want {
				t.Fatalf("cleanExportText(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if shortened != 0 {
				t.Fatalf("shortened = %d, want 0", shortened)
			}
		})
	}
}

// TestShortenBacktickRunsReportsCount pins review 2-p W3: the shortening helper
// says whether and how many runs it shortened, so the entry can be marked.
func TestShortenBacktickRunsReportsCount(t *testing.T) {
	tick := func(n int) string { return strings.Repeat("`", n) }
	cases := []struct {
		name, in, want string
		runs           int
	}{
		{"a run of 8 is kept", "a" + tick(8) + "b", "a" + tick(8) + "b", 0},
		{"a run of 9 is cut to 8", "a" + tick(9) + "b", "a" + tick(8) + "b", 1},
		{"a long run is one run", tick(1000), tick(8), 1},
		{"two long runs and a short one", tick(9) + "x" + tick(3) + "y" + tick(20), tick(8) + "x" + tick(3) + "y" + tick(8), 2},
		{"no backtick at all", "plain", "plain", 0},
		{"a run at the end", "x" + tick(12), "x" + tick(8), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, n := shortenBacktickRuns(tc.in)
			if got != tc.want || n != tc.runs {
				t.Fatalf("shortenBacktickRuns = (%q, %d), want (%q, %d)", got, n, tc.want, tc.runs)
			}
			// cleanExportText reports the same count for the same value.
			cleaned, n2 := cleanExportText(tc.in)
			if cleaned != tc.want || n2 != tc.runs {
				t.Fatalf("cleanExportText = (%q, %d), want (%q, %d)", cleaned, n2, tc.want, tc.runs)
			}
		})
	}
}

// TestPrepareTextReportsShortenedPerEntry pins that every pipeline gives the
// per-entry count back (for step 5c to print beside the entry) and adds it to the
// notes. Control: a value with no long run reports zero.
func TestPrepareTextReportsShortenedPerEntry(t *testing.T) {
	var notes exportNotes
	_, i1 := prepareText("a"+strings.Repeat("`", 12)+"b", redactOptions{}, &notes)
	_, i2 := prepareText(strings.Repeat("`", 9)+"x"+strings.Repeat("`", 9), redactOptions{}, &notes)
	_, i0 := prepareText("no long run `` here", redactOptions{}, &notes)
	n1, n2, n0 := i1.Shortened, i2.Shortened, i0.Shortened
	if n1 != 1 || n2 != 2 || n0 != 0 {
		t.Fatalf("per-entry counts = %d, %d, %d; want 1, 2, 0", n1, n2, n0)
	}
	if notes.backtickRunsShortened != 3 {
		t.Fatalf("notes.backtickRunsShortened = %d, want 3", notes.backtickRunsShortened)
	}
	// Every wrapper reports its own value's count.
	run := strings.Repeat("`", 10)
	if got := prepareOutput(run, redactOptions{}, nil).Shortened; got != 1 {
		t.Fatalf("prepareOutput Shortened = %d, want 1", got)
	}
	if got := prepareBlock(run, maxTaskBytes, redactOptions{}, nil).Shortened; got != 1 {
		t.Fatalf("prepareBlock Shortened = %d, want 1", got)
	}
	if got := prepareSpan(run, redactOptions{}, nil).Shortened; got != 1 {
		t.Fatalf("prepareSpan Shortened = %d, want 1", got)
	}
	if got := prepareDiff(run, redactOptions{}, nil, newDiffBudget()).Shortened; got != 1 {
		t.Fatalf("prepareDiff Shortened = %d, want 1", got)
	}
	if got := prepareOutput("plain", redactOptions{}, nil).Shortened; got != 0 {
		t.Fatalf("prepareOutput Shortened on plain text = %d, want 0", got)
	}
}

// TestRedact is design test 29, rule by rule: positive and negative rows, each
// hit counted by rule.
func TestRedact(t *testing.T) {
	skAnt := fakeToken("sk-", "ant-", 31, 0)
	skPlain := fakeToken("s", "k-", 30, 3)
	ghp := fakeToken("gh", "p_", 40, 5)
	gho := fakeToken("gh", "o_", 40, 6)
	ghs := fakeToken("gh", "s_", 40, 7)
	pat := fakeToken("github", "_pat_", 40, 8)
	xoxb := fakeToken("xo", "xb-", 24, 9)
	xoxp := fakeToken("xo", "xp-", 24, 10)
	akia := "AK" + "IA" + "ABCDEFGHIJKLMNOP"
	jwt := "ey" + "Jhbgcioi" + "." + "eyJzdWIiOiIx" + "." + "c2lnbmF0dXJl"
	pk := pemHeader("RSA ")
	pkEnd := pemFooter("RSA ")
	// The PGP form ends its words with "BLOCK".
	pgpBegin := "-----" + "BEGIN PGP " + "PRIVATE KEY BLOCK-----"
	pgpEnd := "-----" + "END PGP " + "PRIVATE KEY BLOCK-----"

	cases := []struct {
		name string
		rule redactRule
		in   string
		want string
		hits int
	}{
		// Rule 1: private key blocks.
		{"key block", redactPrivateKey, "before\n" + pk + "\nAAAA\nBBBB\n" + pkEnd + "\nafter", "before\n[redacted: private key]\nafter", 1},
		{"key block without end runs to the end", redactPrivateKey, "x\n" + pk + "\nAAAA\nBBBB", "x\n[redacted: private key]", 1},
		{"plain key header", redactPrivateKey, pemHeader("") + "\nQQ\n" + pemFooter("") + "!", "[redacted: private key]!", 1},
		{"key block behind a diff plus", redactPrivateKey, "+" + pk + "\n+AAAA\n+" + pkEnd + "\n+next", "+[redacted: private key]\n+next", 1},
		{"key block behind a diff minus", redactPrivateKey, "-" + pk + "\n-AAAA\n-" + pkEnd + "\n-next", "-[redacted: private key]\n-next", 1},
		{"key block behind a context space", redactPrivateKey, " " + pk + "\n AAAA\n " + pkEnd + "\n next", " [redacted: private key]\n next", 1},
		{"key block mid line", redactPrivateKey, "key=" + pk + " AAAA " + pkEnd + " tail", "key=[redacted: private key] tail", 1},
		{"public key is not a private key", redactPrivateKey, "-----" + "BEGIN PUBLIC KEY-----\nAAAA\n-----" + "END PUBLIC KEY-----", "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----", 0},
		{"certificate is not a private key", redactPrivateKey, "-----" + "BEGIN CERTIFICATE-----", "-----BEGIN CERTIFICATE-----", 0},
		{"pgp private key block", redactPrivateKey, "before\n" + pgpBegin + "\nAAAA\n" + pgpEnd + "\nafter", "before\n[redacted: private key]\nafter", 1},
		{"end line with no begin takes the value before it", redactPrivateKey, "AAAA\nBBBB\n" + pkEnd + "\nafter", fmt.Sprintf("[redacted: private key, %d bytes removed]\nafter", len("AAAA\nBBBB\n"+pkEnd)), 1},
		{"end line with no begin, behind a diff plus", redactPrivateKey, "+AAAA\n+BBBB\n+" + pkEnd + "\n+next", fmt.Sprintf("[redacted: private key, %d bytes removed]\n+next", len("+AAAA\n+BBBB\n+"+pkEnd)), 1},
		{"orphan public key end is not a private key", redactPrivateKey, "AAAA\n-----" + "END PUBLIC KEY-----", "AAAA\n-----END PUBLIC KEY-----", 0},

		// Rule 2: authorization values.
		{"bearer", redactAuthorization, "Authorization: Bearer abc.def-123", "Authorization: Bearer [redacted]", 1},
		{"basic lower case", redactAuthorization, "authorization: basic dXNlcjpwYXNz", "authorization: basic [redacted]", 1},
		{"token word", redactAuthorization, "Authorization: token abcdef", "Authorization: token [redacted]", 1},
		{"json form", redactAuthorization, `"Authorization": "Bearer abc"`, `"Authorization": "Bearer [redacted]"`, 1},
		{"authorization with no scheme", redactAuthorization, "Authorization: required for this call", "Authorization: required for this call", 0},
		{"the word authorization in prose", redactAuthorization, "the Authorization header is optional", "the Authorization header is optional", 0},
		{"bearer with a quoted word", redactAuthorization, `Authorization: Bearer "abc"`, `Authorization: Bearer "[redacted]"`, 1},
		{"basic with a single quoted word", redactAuthorization, `authorization: basic 'dXNlcjpwYXNz'`, `authorization: basic '[redacted]'`, 1},

		// Rule 3: secret assignments.
		{"api key", redactAssignment, "API_KEY=abcdef", "API_KEY=[redacted]", 1},
		{"name around the keyword", redactAssignment, "export MY_SECRET_THING=hunter2 go test", "export MY_SECRET_THING=[redacted] go test", 1},
		{"colon form", redactAssignment, "db_passwd: hunter2", "db_passwd: [redacted]", 1},
		{"json quoted value", redactAssignment, `{"password": "hunter two"}`, `{"password": [redacted]}`, 1},
		{"lower case token", redactAssignment, "access_token=xyz", "access_token=[redacted]", 1},
		{"private key and credential names", redactAssignment, "PRIVATE_KEY=a CREDENTIAL=b ACCESS_KEY=c APIKEY=d", "PRIVATE_KEY=[redacted] CREDENTIAL=[redacted] ACCESS_KEY=[redacted] APIKEY=[redacted]", 4},
		{"the word token in a sentence", redactAssignment, "the token is expired and the secret is out", "the token is expired and the secret is out", 0},
		{"password in prose with no value", redactAssignment, "PASSWORD must be set before login", "PASSWORD must be set before login", 0},
		{"name with no value", redactAssignment, "TOKEN=\nnext line", "TOKEN=\nnext line", 0},
		{"prompt ending in a colon", redactAssignment, "Enter token:\nnext", "Enter token:\nnext", 0},
		{"hyphen api key header", redactAssignment, "x-api-key: opaque123", "x-api-key: [redacted]", 1},
		{"hyphen api key in json", redactAssignment, `{"api-key": "opaque 123"}`, `{"api-key": [redacted]}`, 1},
		{"hyphen forms of the other key names", redactAssignment, "private-key=a access-key=b", "private-key=[redacted] access-key=[redacted]", 2},
		{"api-key in prose with no value", redactAssignment, "the api-key is set", "the api-key is set", 0},

		// Rule 4: known token shapes.
		{"sk-ant token", redactTokenShape, "key " + skAnt + " end", "key [redacted] end", 1},
		{"sk token", redactTokenShape, "key " + skPlain + " end", "key [redacted] end", 1},
		{"ghp token", redactTokenShape, ghp, "[redacted]", 1},
		{"gho token", redactTokenShape, gho, "[redacted]", 1},
		{"ghs token", redactTokenShape, ghs, "[redacted]", 1},
		{"github pat", redactTokenShape, pat, "[redacted]", 1},
		{"slack bot token", redactTokenShape, xoxb, "[redacted]", 1},
		{"slack user token", redactTokenShape, xoxp, "[redacted]", 1},
		{"aws access key id", redactTokenShape, "id " + akia + ".", "id [redacted].", 1},
		{"jwt", redactTokenShape, "jwt " + jwt, "jwt [redacted]", 1},
		{"sk- too short", redactTokenShape, "sk-" + keyBody(10, 0), "sk-" + keyBody(10, 0), 0},
		{"inside the word task", redactTokenShape, "task-" + keyBody(30, 0), "task-" + keyBody(30, 0), 0},
		{"ghp_ too short", redactTokenShape, "gh" + "p_" + keyBody(10, 0), "gh" + "p_" + keyBody(10, 0), 0},
		{"akia too short", redactTokenShape, "AK" + "IA" + "ABC", "AK" + "IA" + "ABC", 0},

		// Rule 5: credentials in a URL.
		{"url password", redactURLCredential, "git clone https://user:pw123@example.invalid/x.git", "git clone https://user:[redacted]@example.invalid/x.git", 1},
		{"url without credentials", redactURLCredential, "https://example.invalid:8080/x", "https://example.invalid:8080/x", 0},
		{"url with a user only", redactURLCredential, "ssh://git@example.invalid/x", "ssh://git@example.invalid/x", 0},
		{"a path ending in .key", redactURLCredential, "see certs/server.key and /etc/ssl/a.key", "see certs/server.key and /etc/ssl/a.key", 0},
		{"url with an empty user", redactURLCredential, "REDIS=redis://:pw123@cache.invalid:6379/0", "REDIS=redis://:[redacted]@cache.invalid:6379/0", 1},
		{"url with a port and no credentials", redactURLCredential, "redis://cache.invalid:6379/0", "redis://cache.invalid:6379/0", 0},
		{"url with a user and a port", redactURLCredential, "ssh://git@host.invalid:22/x", "ssh://git@host.invalid:22/x", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var notes exportNotes
			got := redactText(tc.in, redactOptions{}, &notes)
			if got != tc.want {
				t.Fatalf("redactText:\n got  %q\n want %q", got, tc.want)
			}
			if notes.redactions[tc.rule] != tc.hits {
				t.Fatalf("rule %q hits = %d, want %d", redactRuleNames[tc.rule], notes.redactions[tc.rule], tc.hits)
			}
			total := 0
			for _, n := range notes.redactions {
				total += n
			}
			if total != tc.hits {
				t.Fatalf("hits on other rules: %v, want only %d on %q", notes.redactions, tc.hits, redactRuleNames[tc.rule])
			}
		})
	}
}

// TestRedactRuleNames checks every rule has a label for Export notes.
func TestRedactRuleNames(t *testing.T) {
	for i, name := range redactRuleNames {
		if name == "" {
			t.Fatalf("rule %d has no name", i)
		}
	}
}

// TestRedactOneValueByTwoRulesCountsOnce pins that a value redacted by an
// earlier rule is not redacted and counted again by a later one.
func TestRedactOneValueByTwoRulesCountsOnce(t *testing.T) {
	var notes exportNotes
	in := "API_KEY=" + fakeToken("sk-", "ant-", 31, 0) + " Authorization: Bearer " + fakeToken("gh", "p_", 40, 1)
	got := redactText(in, redactOptions{}, &notes)
	if want := "API_KEY=[redacted] Authorization: Bearer [redacted]"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if notes.redactions[redactAssignment] != 1 || notes.redactions[redactAuthorization] != 1 || notes.redactions[redactTokenShape] != 0 {
		t.Fatalf("counts = %v", notes.redactions)
	}

	// Review 4a W4: a placeholder that is not the whole of the later rule's group
	// (a quoted JSON value, or a value its pattern ends inside at a space) is
	// still left alone, and a key block named by a secret name is counted once
	// with its placeholder whole.
	pk, pkEnd := pemHeader(""), pemFooter("")
	cases := []struct {
		name, in, want string
	}{
		{"service account json", `{"private_key": "` + pk + `\n` + keyBody(20, 0) + `\n` + pkEnd + `\n", "x": 1}`, `{"private_key": "[redacted: private key]", "x": 1}`},
		{"assignment of a block", "PRIVATE_KEY=" + pk + "\n" + keyBody(20, 1) + "\n" + pkEnd + " tail", "PRIVATE_KEY=[redacted: private key] tail"},
		{"a token under a secret name", "TOKEN=" + fakeToken("gh", "p_", 40, 3) + " x", "TOKEN=[redacted] x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var notes exportNotes
			got := redactText(tc.in, redactOptions{}, &notes)
			total := 0
			for _, n := range notes.redactions {
				total += n
			}
			if got != tc.want || total != 1 {
				t.Fatalf("got (%q, %d hits %v), want (%q, 1 hit)", got, total, notes.redactions, tc.want)
			}
		})
	}

	// The skip is for a whole placeholder only: text next to one is a value.
	t.Run("a typed placeholder does not shelter a value", func(t *testing.T) {
		var notes exportNotes
		got := redactText("PASS"+"WORD=hunter2[redacted]", redactOptions{}, &notes)
		if want := "PASS" + "WORD=[redacted]"; got != want || notes.redactions[redactAssignment] != 1 {
			t.Fatalf("got %q (%v), want %q", got, notes.redactions, want)
		}
	})
}

// TestRedactRunsInLinearTime runs a 1 MiB input made of near misses and of the
// shapes most likely to make a backtracking engine slow, against a generous
// bound. RE2 is linear in the input, so only a regression to a different engine
// or a quadratic wrapper could fail it.
func TestRedactRunsInLinearTime(t *testing.T) {
	unit := "sk-short ghp_short TOKEN PASSWORD " + pemHeader("RSA ")[:20] + " Authorization: required https://u@h /home/x\n"
	var b strings.Builder
	for b.Len() < 1<<19 {
		b.WriteString(unit)
	}
	for b.Len() < 3<<18 {
		b.WriteString("TOKEN")
	}
	for b.Len() < 1<<20 {
		b.WriteString("a:b")
	}
	in := b.String()
	start := time.Now()
	got := redactText(in, redactOptions{Home: "/home/x", Workspaces: []string{"/work/p"}}, &exportNotes{})
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("redacting %d bytes took %v", len(in), elapsed)
	}
	if len(got) == 0 {
		t.Fatal("empty result")
	}
}

// TestRedactBeforeTrim is the order cases of design test 29: the whole value is
// redacted before any cut, so no fragment of a secret survives a cut. Each case
// runs the real pipeline and the naive trim-first one, which must leak, so the
// test can fail.
func TestRedactBeforeTrim(t *testing.T) {
	// (a) A token that begins before the 240-rune line cut and ends after it.
	t.Run("token straddling the line cut", func(t *testing.T) {
		// The padding is "." so the token follows a word boundary, as a real
		// one follows "=", a quote or a space.
		tok := fakeToken("gh", "p_", 40, 2)
		in := strings.Repeat(".", 230) + tok + " tail"
		got := prepareOutput(in, redactOptions{}, nil).Text
		if fragmentLeaked(got, tok, 8) {
			t.Fatalf("a fragment of the token survived the cut: %q", got)
		}
		if !strings.Contains(got, "[redacted]") {
			t.Fatalf("no redaction marker in %q", got)
		}
		if !fragmentLeaked(naiveOutput(in), tok, 8) {
			t.Fatal("control: the trim-first pipeline did not leak, so the test cannot fail")
		}
	})

	// (b) A 24 character token that a cut shortens to 15, below rule 4's 20.
	t.Run("token a cut would shorten below the rule minimum", func(t *testing.T) {
		tok := "sk-" + keyBody(24, 4)
		in := strings.Repeat(".", 225) + tok
		got := prepareOutput(in, redactOptions{}, nil).Text
		if fragmentLeaked(got, tok, 8) {
			t.Fatalf("a fragment of the token survived the cut: %q", got)
		}
		if got != strings.Repeat(".", 225)+"[redacted]" {
			t.Fatalf("token not redacted whole: %q", got)
		}
		leak := naiveOutput(in)
		if !fragmentLeaked(leak, tok, 8) {
			t.Fatalf("control: the trim-first pipeline did not leak: %q", leak)
		}
	})

	// (a) again, at the byte cap and the head and tail cut together: the tail
	// lines are tokens that fill the line, and the sizes are searched so the 8
	// KiB cap lands 10 to 16 characters into one of them.
	//
	// Why the control leaks although the real pipeline may not cut at all: the
	// real order redacts first, so each token line shrinks to a placeholder and
	// the shown text may stay under the cap; the assertion is only that no
	// fragment survives. The trim-first order measures the cap on the unredacted
	// lines, so the cap acts and lands inside a token, leaving a prefix shorter
	// than rule 4's minimum that no rule recognises. Reversing the order
	// therefore still makes this row fail, by the control's check.
	t.Run("token straddling the byte cap and the head and tail cut", func(t *testing.T) {
		const capMarker = "[... output cut to 8 KiB ...]"
		const omitted = "[... 5 lines omitted ...]"
		capOff := outputMaxBytes - len(capMarker) - 1
		var headLen, tailLen, cutLine int
		for h := 100; h <= 240 && tailLen == 0; h++ {
			for tl := 200; tl <= 240; tl++ {
				pos := capOff - (outputHeadLines*(h+1) + len(omitted) + 1)
				if pos < 0 {
					continue
				}
				if k, f := pos/(tl+1), pos%(tl+1); k < outputTailLines && f >= 10 && f <= 16 {
					headLen, tailLen, cutLine = h, tl, k
					break
				}
			}
		}
		if tailLen == 0 {
			t.Fatal("no head and tail sizes put the byte cap inside a tail line")
		}
		var lines, tails []string
		for i := 0; i < outputHeadLines; i++ {
			lines = append(lines, strings.Repeat("a", headLen))
		}
		for i := 0; i < 5; i++ {
			lines = append(lines, "middle")
		}
		for i := 0; i < outputTailLines; i++ {
			tok := "gh" + "p_" + keyBody(tailLen-4, i)
			tails = append(tails, tok)
			lines = append(lines, tok)
		}
		in := strings.Join(lines, "\n")
		got := prepareOutput(in, redactOptions{}, nil).Text
		for _, tok := range tails {
			if fragmentLeaked(got, tok, 8) {
				t.Fatalf("a fragment of a tail token survived: %q", got)
			}
		}
		leak := naiveOutput(in)
		if !fragmentLeaked(leak, tails[cutLine], 8) {
			t.Fatalf("control: the trim-first pipeline did not leak the cut line")
		}
	})

	// (c) A private key in a diff, behind a diff prefix, with the 4000 line cut
	// falling inside the body. This row has no trim-first control that can leak,
	// and cannot have one: a diff is cut from the end, so the key's header is
	// always in the kept head, and a key with no END line is redacted to the end
	// of whatever text is left, which is every kept body line. A trim-first
	// order would still pass here. The diff's order is pinned by the next row,
	// which does have a control that leaks.
	t.Run("private key in a diff cut inside the body", func(t *testing.T) {
		var lines []string
		lines = append(lines, "--- a/k", "+++ b/k", "@@ -0,0 +1,4100 @@", "+"+pemHeader("RSA "))
		var body []string
		for i := 0; i < 4100; i++ {
			l := "+" + keyBody(64, i)
			body = append(body, l)
			lines = append(lines, l)
		}
		lines = append(lines, "+"+pemFooter("RSA "), "+after")
		in := strings.Join(lines, "\n")
		var notes exportNotes
		res := prepareDiff(in, redactOptions{}, &notes, newDiffBudget())
		for _, i := range []int{0, 1, 2000, 3990, 4099} {
			if fragmentLeaked(res.Text, body[i][1:], 8) {
				t.Fatalf("body line %d leaked", i)
			}
		}
		if !strings.Contains(res.Text, "+[redacted: private key]") || notes.redactions[redactPrivateKey] != 1 {
			t.Fatalf("key block not redacted whole: hits %v, text %q", notes.redactions, res.Text)
		}
	})

	// (c) again, the diff row with a control that can leak: the first line is the
	// only one the byte cap can cut inside, and a token that straddles that cut
	// is shortened below rule 4's minimum when the cut comes first. The line is
	// built so the cap lands 16 characters into the token.
	t.Run("token straddling the diff's first-line byte cut", func(t *testing.T) {
		tok := fakeToken("gh", "p_", 40, 3)
		in := "+" + strings.Repeat(".", maxDiffBytes-17) + tok + " tail"
		var notes exportNotes
		res := prepareDiff(in, redactOptions{}, &notes, newDiffBudget())
		if fragmentLeaked(res.Text, tok, 8) {
			t.Fatalf("a fragment of the token survived the cut (%d bytes shown)", len(res.Text))
		}
		if notes.redactions[redactTokenShape] != 1 || !strings.HasSuffix(res.Text, "[redacted] tail") {
			t.Fatalf("token not redacted whole: hits %v", notes.redactions)
		}
		leak := naiveDiff(in)
		if !fragmentLeaked(leak, tok, 8) {
			t.Fatal("control: the trim-first pipeline did not leak, so the test cannot fail")
		}
	})

	// (c) again at the command output cut: the key begins in the lines the head
	// and tail rule omits, so the tail starts inside the body and has no header.
	// The key's value ends inside the body (the output stops there), so there is
	// no END line, and a trim-first pipeline has nothing to find: it leaks.
	// With an END line in the tail the trim-first order does not leak either,
	// because the orphan END rule (rule 1) redacts back from it to the start of
	// the text; the second row pins that, and says so, since no control can leak
	// there.
	for _, withFooter := range []bool{false, true} {
		name := "private key in output cut inside the body, no end line"
		if withFooter {
			name = "private key in output cut inside the body, end line in the tail"
		}
		t.Run(name, func(t *testing.T) {
			var lines, body []string
			for i := 0; i < 100; i++ {
				switch {
				case i == 24:
					lines = append(lines, pemHeader("RSA "))
				case i == 89 && withFooter:
					lines = append(lines, pemFooter("RSA "))
				case i > 24 && (i < 89 || !withFooter):
					l := keyBody(64, i)
					body = append(body, l)
					lines = append(lines, l)
				default:
					lines = append(lines, fmt.Sprintf("line %d", i))
				}
			}
			in := strings.Join(lines, "\n")
			got := prepareOutput(in, redactOptions{}, nil).Text
			for _, l := range body {
				if fragmentLeaked(got, l, 8) {
					t.Fatalf("a body line leaked: %q", got)
				}
			}
			// Line 85 is in the tail of the naive trim and has no header above it.
			leaks := fragmentLeaked(naiveOutput(in), lines[85], 8)
			if !withFooter && !leaks {
				t.Fatal("control: the trim-first pipeline did not leak")
			}
			if withFooter && leaks {
				t.Fatal("the orphan end line rule did not cover the cut tail")
			}
		})
	}
}

// TestHideLocalPaths is design test 30 at the helper level, with the pins on
// what is not hidden.
func TestHideLocalPaths(t *testing.T) {
	opts := redactOptions{Home: "/data/dev", Workspaces: []string{"/work/proj", "/private/work/proj"}}
	cases := []struct {
		name, in, want string
		hits           int
	}{
		{"home", "/data/dev/notes.txt", "~/notes.txt", 1},
		{"home alone", "cd /data/dev", "cd ~", 1},
		{"workspace", "/work/proj/main.go", "<workspace>/main.go", 1},
		{"the other form of the workspace", "/private/work/proj/a.go", "<workspace>/a.go", 1},
		{"generic mac home", "open /Users/alice/x", "open ~/x", 1},
		{"generic linux home", "/home/bob/x", "~/x", 1},
		{"generic windows home", `C:\Users\carol\x`, `~\x`, 1},
		{"in a command", "cd /home/bob/proj && ls /Users/dan/y", "cd ~/proj && ls ~/y", 2},
		{"in an assignment", "PATH=/a:/home/bob/bin", "PATH=/a:~/bin", 1},
		{"relative path unchanged", "internal/session/export_text.go", "internal/session/export_text.go", 0},
		{"system path unchanged", "/usr/bin/go", "/usr/bin/go", 0},
		{"name that only starts like the home", "/data/devious/x", "/data/devious/x", 0},
		{"workspace inside another path", "/other/work/proj/a", "/other/work/proj/a", 0},
		{"workspace-like name", "/work/projx/a", "/work/projx/a", 0},
		{"home in the middle of a longer path", "/mnt/data/dev/x", "/mnt/data/dev/x", 0},

		// Shapes the rule's own wording covers (review 4a W2 and S3).
		{"file url, generic home", "file:///Users/alice/proj/x", "file://~/proj/x", 1},
		{"file url, exact home", "file:///data/dev/x", "file://~/x", 1},
		{"file url, exact workspace", "file:///work/proj/x", "file://<workspace>/x", 1},
		{"flag, generic mac home", "cc -I/Users/alice/include", "cc -I~/include", 1},
		{"flag, generic linux home", "ld -L/home/bob/lib", "ld -L~/lib", 1},
		{"flag, exact home", "cc -I/data/dev/include", "cc -I~/include", 1},
		{"flag, exact workspace", "cc -I/work/proj/inc", "cc -I<workspace>/inc", 1},
		{"flag at the start of the text", "-L/home/bob/lib", "-L~/lib", 1},
		{"home with no trailing slash", "HOME=/Users/alice", "HOME=~", 1},
		{"two homes in one path list", "/home/bob:/home/carol/bin:", "~:~/bin:", 2},
		{"windows forward slashes", "C:/Users/x/proj", "~/proj", 1},
		{"windows json escaped", `C:\\Users\\x\\proj`, `~\\proj`, 1},
		{"wsl mount", "/mnt/c/Users/x/proj", "~/proj", 1},
		{"root followed by a dot and a name is another path", "/work/proj.bak/x", "/work/proj.bak/x", 0},
		{"root followed by a sentence dot", "see /work/proj. Then", "see <workspace>. Then", 1},
		{"a flag with a longer name is no flag", "-include/Users/alice/y", "-include/Users/alice/y", 0},
		{"a flag glued to a word is no flag", "x-I/Users/alice/y", "x-I/Users/alice/y", 0},
		{"a placeholder user name is not a name", "/Users/<name>/x", "/Users/<name>/x", 0},
		{"users folder on a web host", "http://example.invalid/Users/x/y", "http://example.invalid/Users/x/y", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var n int
			if got := hideLocalPaths(tc.in, opts, &n); got != tc.want || n != tc.hits {
				t.Fatalf("hideLocalPaths(%q) = (%q, %d), want (%q, %d)", tc.in, got, n, tc.want, tc.hits)
			}
		})
	}

	t.Run("empty options skip the exact rules", func(t *testing.T) {
		var n int
		if got := hideLocalPaths("/data/dev/x and /", redactOptions{Home: "", Workspaces: []string{"", "/"}}, &n); got != "/data/dev/x and /" || n != 0 {
			t.Fatalf("got (%q, %d)", got, n)
		}
	})

	t.Run("the paths are hidden in every shown context", func(t *testing.T) {
		in := "see /Users/alice/x and /home/bob/x and " + `C:\Users\carol\x` + " in /work/proj/f"
		want := "see ~/x and ~/x and ~\\x in <workspace>/f"
		check := func(what, got string) {
			t.Helper()
			if got != want {
				t.Fatalf("%s: got %q, want %q", what, got, want)
			}
		}
		check("argv span", prepareSpan(in, opts, nil).Text)
		check("output", prepareOutput(in, opts, nil).Text)
		check("final report", prepareBlock(in, maxReportBytes, opts, nil).Text)
		check("diff", prepareDiff(in, opts, nil, newDiffBudget()).Text)
	})

	t.Run("the paths are counted by the local path rule", func(t *testing.T) {
		var notes exportNotes
		redactText("/home/bob/x /work/proj/y", opts, &notes)
		if notes.redactions[redactLocalPath] != 2 {
			t.Fatalf("local path hits = %d, want 2", notes.redactions[redactLocalPath])
		}
	})

	// The limit of the claim (design 3.5): these pass through, and the document's
	// fixed note (step 5c) says they may. A change that starts to hide them must
	// update that note on purpose, and this row with it.
	t.Run("what is not recognised passes through", func(t *testing.T) {
		for _, in := range []string{
			"github.com/alice/repo",
			"Author: A Person <a@example.invalid>",
			"/Volumes/work/x",
		} {
			if got := redactText(in, opts, nil); got != in {
				t.Fatalf("redactText(%q) = %q, want it unchanged", in, got)
			}
		}
	})
}

// TestRedactAssignmentQuotedForms is review 4a-p WA: a secret assignment whose
// value starts with an escaped quote or a single quote, or holds a quote, is
// redacted whole, with no tail left behind. The control rows show the rule still
// leaves prose alone and still redacts the plain form.
func TestRedactAssignmentQuotedForms(t *testing.T) {
	tail := keyBody(20, 3) // stands for the rest of a value; it must never show
	cases := []struct {
		name, in, want string
	}{
		{"escaped double quotes with spaces", `password=\"abc ` + tail + `\" next`, `password=[redacted] next`},
		{"escaped quotes in a doubly encoded json value", `{\"password\":\"abc ` + tail + `\",\"x\":1}`, `{\"password\":[redacted],\"x\":1}`},
		{"escaped quote with no closing one runs to the line end", `password=\"abc ` + tail + "\nnext line", "password=[redacted]\nnext line"},
		{"single quotes with spaces", `password='abc ` + tail + `' next`, `password=[redacted] next`},
		{"single quote that is never closed", `password='abc ` + tail + "\nnext line", "password=[redacted]\nnext line"},
		{"double quote that is never closed", `password="abc ` + tail + "\nnext line", "password=[redacted]\nnext line"},
		{"a quote inside an unquoted value", `password=ab'` + tail + ` next`, `password=[redacted] next`},
		{"an escaped quote inside an unquoted value", `password=ab\"` + tail + ` next`, `password=[redacted] next`},
		// Review 4c-2 W2: an escaped quote inside a double-quoted value does not end it.
		{"escaped quote inside a double-quoted json value", `{"password": "ab\"` + tail + `", "x": 1}`, `{"password": [redacted], "x": 1}`},
		{"escaped quote then spaces in a double-quoted value", `password="ab\"cd ` + tail + `" next`, `password=[redacted] next`},
		{"escaped quote with no closing quote runs to the line end", `password="ab\"` + tail + "\nnext line", "password=[redacted]\nnext line"},
		// Controls for the same form: a closed quote with no escape, an escaped
		// backslash before the closing quote (the quote does close the value), and a
		// backslash that escapes another character.
		{"double-quoted value with no escape", `password="ab` + tail + `" next`, `password=[redacted] next`},
		{"escaped backslash before the closing quote", `password="ab\\` + `" next`, `password=[redacted] next`},
		{"backslash escaping another character", `password="a\nb` + tail + `" next`, `password=[redacted] next`},
		// Controls: what the rule did before, and what it leaves alone.
		{"plain value is still redacted", `password=` + tail + ` next`, `password=[redacted] next`},
		{"closed double quotes are still one value", `password="abc ` + tail + `" next`, `password=[redacted] next`},
		{"prose with the word is untouched", `the password was changed yesterday`, `the password was changed yesterday`},
		{"no value is untouched", "password=\nnext", "password=\nnext"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactText(tc.in, redactOptions{}, nil)
			if got != tc.want {
				t.Fatalf("redactText:\n got  %q\n want %q", got, tc.want)
			}
			if strings.Contains(tc.in, tail) && fragmentLeaked(got, tail, 8) {
				t.Fatalf("a tail of the value leaked: %q", got)
			}
		})
	}
}

// TestHideLocalPathsSpacedUserName is review 4a-p WB: a home path whose user name
// holds a space is hidden whole, the second word included. The control rows show a
// one-word name is still the plain rule's and that prose after a name is not
// swallowed.
func TestHideLocalPathsSpacedUserName(t *testing.T) {
	cases := []struct {
		name, in, want string
		hits           int
	}{
		{"mac home with two words", "/Users/Jane Doe/proj/a.go", "~/proj/a.go", 1},
		{"linux home with three words", "/home/Jane Q Doe/x", "~/x", 1},
		{"in quotes with no trailing slash", `cd "/home/Jane Doe"`, `cd "~"`, 1},
		{"windows home", `C:\Users\Jane Doe\proj`, `~\proj`, 1},
		{"windows json escaped", `C:\\Users\\Jane Doe\\proj`, `~\\proj`, 1},
		{"wsl home", "/mnt/c/Users/Jane Doe/x", "~/x", 1},
		{"after a file url", "file:///Users/Jane Doe/x", "file://~/x", 1},
		// Controls.
		{"one word name is still the plain rule", "/Users/alice/x", "~/x", 1},
		{"prose after a one word name is kept", "/Users/alice and then /x", "~ and then /x", 1},
		{"a bare users folder in prose is no path", "the /Users/ and /home/ folders", "the /Users/ and /home/ folders", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var n int
			if got := hideLocalPaths(tc.in, redactOptions{}, &n); got != tc.want || n != tc.hits {
				t.Fatalf("hideLocalPaths(%q) = (%q, %d), want (%q, %d)", tc.in, got, n, tc.want, tc.hits)
			}
			if strings.Contains(tc.in, "Doe") && strings.Contains(tc.want, "Doe") {
				t.Fatalf("test setup: the want holds the second word")
			}
		})
	}
}

// TestRedactOrphanKeyEndIsBounded is review 4a-p WC: an END line with no BEGIN
// removes at most maxOrphanKeyBodyBytes before it, the placeholder says how many
// bytes went, and a second orphan does not reach into what the first removed. The
// control is the short value, where the whole text before the END line goes, as
// the design's rule intends.
func TestRedactOrphanKeyEndIsBounded(t *testing.T) {
	end := pemFooter("RSA ")
	placeholder := func(n int) string { return fmt.Sprintf("[redacted: private key, %d bytes removed]", n) }
	// The bound is pinned here as a number, so a change to it is a change to this
	// test too (the design says 16 KiB).
	const bound = 16 << 10
	if maxOrphanKeyBodyBytes != bound {
		t.Fatalf("maxOrphanKeyBodyBytes = %d, the design says %d", maxOrphanKeyBodyBytes, bound)
	}

	t.Run("a long value keeps what is out of reach", func(t *testing.T) {
		head := strings.Repeat("ordinary log line\n", 3000) // 54000 bytes
		in := head + end + "\nafter"
		var n int
		got := redactPrivateKeys(in, &n)
		removed := bound + len(end)
		want := head[:len(head)-bound] + placeholder(removed) + "\nafter"
		if got != want || n != 1 {
			t.Fatalf("got %d bytes with %d hits, want %d bytes (the head kept, %d removed)", len(got), n, len(want), removed)
		}
	})

	t.Run("a short value is removed from its start", func(t *testing.T) {
		in := "AAAA\nBBBB\n" + end + "\nafter"
		var n int
		got := redactPrivateKeys(in, &n)
		if want := placeholder(len("AAAA\nBBBB\n"+end)) + "\nafter"; got != want || n != 1 {
			t.Fatalf("got %q with %d hits, want %q", got, n, want)
		}
	})

	t.Run("two orphan end lines remove two stretches", func(t *testing.T) {
		gap := strings.Repeat("x", 30000)
		in := "start\n" + end + "\n" + gap + "\n" + end + "\ntail"
		var n int
		got := redactPrivateKeys(in, &n)
		first := placeholder(len("start\n" + end))
		if n != 2 || !strings.HasPrefix(got, first) || !strings.HasSuffix(got, "\ntail") {
			t.Fatalf("got %d hits and %q...", n, got[:min(len(got), 80)])
		}
		// The second removal starts at most 16 KiB back, so most of the gap is kept.
		if kept := strings.Count(got, "x"); kept != 30000-(maxOrphanKeyBodyBytes-len("\n")) {
			t.Fatalf("kept %d of the gap's 30000 bytes", kept)
		}
	})

	t.Run("the bound never splits a multi-byte character", func(t *testing.T) {
		in := strings.Repeat("é", maxOrphanKeyBodyBytes) + end // 2 bytes each: the bound falls inside or between
		got := redactPrivateKeys(in, new(int))
		if !utf8.ValidString(got) {
			t.Fatalf("the result is not valid UTF-8")
		}
	})

	t.Run("the placeholder is not read as a value by the next rule", func(t *testing.T) {
		var notes exportNotes
		in := "PRIVATE_KEY=" + placeholder(40) + " tail"
		if got := redactText(in, redactOptions{}, &notes); got != in || notes.redactions[redactAssignment] != 0 {
			t.Fatalf("got %q with %v hits, want the placeholder left alone", got, notes.redactions)
		}
	})
}

// TestFenceBlockpins design 3.4 step 2.
func TestFenceBlock(t *testing.T) {
	cases := []struct {
		name, info, content, want string
	}{
		{"plain", fenceText, "a\nb", "```text\na\nb\n```\n"},
		{"trailing newline not doubled", fenceConsole, "a\n", "```console\na\n```\n"},
		{"empty content", fenceDiff, "", "```diff\n```\n"},
		{"three backticks inside", fenceText, "```", "````text\n```\n````\n"},
		{"four backticks inside", fenceText, "x\n````\ny", "`````text\nx\n````\ny\n`````\n"},
		{"ten backticks inside", fenceText, strings.Repeat("`", 10), strings.Repeat("`", 11) + "text\n" + strings.Repeat("`", 10) + "\n" + strings.Repeat("`", 11) + "\n"},
		{"one backtick gives the minimum", fenceText, "a`b", "```text\na`b\n```\n"},
		{"tildes are never used", fenceText, "~~~", "```text\n~~~\n```\n"},
		{"lines are copied byte for byte", fenceText, "  indented\n\ttab\n", "```text\n  indented\n\ttab\n```\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fenceBlock(tc.info, tc.content); got != tc.want {
				t.Fatalf("fenceBlock = %q, want %q", got, tc.want)
			}
		})
	}
	// The fence is computed on what will be written, so it is at most 9
	// backticks after cleaning, whatever the input held.
	cleaned, _ := cleanExportText(strings.Repeat("`", 5000))
	if got := fenceBlock(fenceText, cleaned); !strings.HasPrefix(got, strings.Repeat("`", 9)+"text\n") {
		t.Fatalf("fence after cleaning is not 9 backticks: %q", got)
	}
}

// TestCodeSpan pins design 3.4 step 3.
func TestCodeSpan(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"plain", "main.go", "`main.go`"},
		{"newline and tab become spaces", "a\nb\tc\r", "`a b c `"},
		{"a backtick inside", "a`b", "``a`b``"},
		{"a run of three inside", "a```b", "````a```b````"},
		{"starts with a backtick", "`a", "`` `a ``"},
		{"ends with a backtick", "a`", "`` a` ``"},
		{"only backticks", "``", "``` `` ```"},
		{"empty", "", "` `"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := codeSpan(tc.in); got != tc.want {
				t.Fatalf("codeSpan(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// numberedLines returns n lines "line 1" to "line n" joined with newlines.
func numberedLines(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	return strings.Join(lines, "\n")
}

// TestTrimOutput is the helper half of design test 19.
func TestTrimOutput(t *testing.T) {
	t.Run("a short output is shown whole", func(t *testing.T) {
		in := numberedLines(20)
		if got := trimOutput(in); got.Text != in || got.LinesOmitted != 0 || got.LinesCut != 0 || got.ByteCapped {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("40 lines exactly has no marker", func(t *testing.T) {
		in := numberedLines(40)
		got := trimOutput(in)
		if got.Text != in || got.LinesOmitted != 0 || strings.Contains(got.Text, "omitted") {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("41 lines has the marker with the count", func(t *testing.T) {
		got := trimOutput(numberedLines(41))
		lines := strings.Split(got.Text, "\n")
		if got.LinesOmitted != 1 || len(lines) != 41 || lines[19] != "line 20" || lines[20] != "[... 1 lines omitted ...]" || lines[21] != "line 22" || lines[40] != "line 41" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("many lines count the omitted ones", func(t *testing.T) {
		got := trimOutput(numberedLines(1000))
		if got.LinesOmitted != 960 || !strings.Contains(got.Text, "[... 960 lines omitted ...]") {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("one trailing newline is dropped", func(t *testing.T) {
		if got := trimOutput("a\nb\n"); got.Text != "a\nb" {
			t.Fatalf("got %q", got.Text)
		}
		if got := trimOutput(""); got.Text != "" {
			t.Fatalf("got %q", got.Text)
		}
	})
	t.Run("a long line is cut at 240 runes", func(t *testing.T) {
		got := trimOutput(strings.Repeat("x", 300) + "\nshort")
		if want := strings.Repeat("x", 240) + "...\nshort"; got.Text != want || got.LinesCut != 1 {
			t.Fatalf("got %+v", got)
		}
		exact := strings.Repeat("x", 240)
		if got := trimOutput(exact); got.Text != exact || got.LinesCut != 0 {
			t.Fatalf("a line of exactly 240 runes was cut: %+v", got)
		}
	})
	t.Run("the byte cap acts, says so and stays inside 8 KiB", func(t *testing.T) {
		lines := make([]string, 40)
		for i := range lines {
			lines[i] = strings.Repeat("y", 240)
		}
		got := trimOutput(strings.Join(lines, "\n"))
		if !got.ByteCapped || len(got.Text) > outputMaxBytes || !strings.HasSuffix(got.Text, "\n[... output cut to 8 KiB ...]") {
			t.Fatalf("got ByteCapped=%v len=%d tail=%q", got.ByteCapped, len(got.Text), got.Text[len(got.Text)-40:])
		}
	})
	t.Run("no cut point splits a character", func(t *testing.T) {
		for _, r := range []string{"é", "€", "𝄞"} {
			for n := 60; n <= 240; n += 7 {
				lines := make([]string, 60)
				for i := range lines {
					lines[i] = strings.Repeat(r, n)
				}
				got := trimOutput(strings.Join(lines, "\n"))
				if !utf8.ValidString(got.Text) || len(got.Text) > outputMaxBytes {
					t.Fatalf("rune %q, %d per line: valid=%v len=%d", r, n, utf8.ValidString(got.Text), len(got.Text))
				}
			}
		}
		got := trimOutput(strings.Repeat("é", 300))
		if want := strings.Repeat("é", 240) + "..."; got.Text != want {
			t.Fatalf("a 300-rune line of two-byte runes was cut wrong: %q", got.Text)
		}
	})
}

// TestTrimBlockAndCutSpan pins the byte caps of the Task, the Final report and
// the one-line spans.
func TestTrimBlockAndCutSpan(t *testing.T) {
	t.Run("under the cap is unchanged", func(t *testing.T) {
		if got := trimBlock("abc", 10); got.Text != "abc" || got.BytesCut != 0 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("over the cap says how much was not shown", func(t *testing.T) {
		in := strings.Repeat("a", maxTaskBytes+100)
		got := prepareBlock(in, maxTaskBytes, redactOptions{}, nil)
		want := strings.Repeat("a", maxTaskBytes) + "\n[... cut: 100 bytes not shown ...]"
		if got.Text != want || got.BytesCut != 100 {
			t.Fatalf("got BytesCut=%d, text tail %q", got.BytesCut, got.Text[len(got.Text)-40:])
		}
	})
	t.Run("the cut does not split a character", func(t *testing.T) {
		got := trimBlock(strings.Repeat("é", 100), 51)
		if !utf8.ValidString(got.Text) || !strings.HasPrefix(got.Text, strings.Repeat("é", 25)+"\n[... cut: 150 bytes") {
			t.Fatalf("got %q", got.Text)
		}
	})
	t.Run("a span is cut at 1 KiB and marked", func(t *testing.T) {
		in := strings.Repeat("p", maxSpanBytes)
		if got := cutSpan(in); got.Text != in || got.Cut {
			t.Fatalf("a span of exactly 1 KiB was cut")
		}
		got := prepareSpan(strings.Repeat("é", 600), redactOptions{}, nil)
		if !got.Cut || !strings.HasSuffix(got.Text, " [... cut ...]") || !utf8.ValidString(got.Text) || len(got.Text) > maxSpanBytes+len(" [... cut ...]") {
			t.Fatalf("got %+v", got)
		}
	})
}

// TestTrimDiff pins the three limits of a shown diff and the document budget.
func TestTrimDiff(t *testing.T) {
	sumOf := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	t.Run("a small diff is shown whole", func(t *testing.T) {
		b := newDiffBudget()
		got := trimDiff("+a\n+b\n", "abc", b)
		if got.Text != "+a\n+b" || !got.Shown || got.LinesCut != 0 || b.remaining != diffBudgetBytes-6 {
			t.Fatalf("got %+v remaining %d", got, b.remaining)
		}
	})
	t.Run("the line cap cuts and the marker carries the whole diff's digest", func(t *testing.T) {
		in := strings.Repeat("+x\n", maxDiffLines+5)
		got := prepareDiff(in, redactOptions{}, nil, newDiffBudget())
		lines := strings.Split(got.Text, "\n")
		want := fmt.Sprintf("[... diff cut: 5 more lines, sha256 %s of the whole diff ...]", sumOf(in))
		if got.LinesCut != 5 || len(lines) != maxDiffLines+1 || lines[maxDiffLines] != want {
			t.Fatalf("LinesCut=%d lines=%d marker=%q", got.LinesCut, len(lines), lines[len(lines)-1])
		}
	})
	t.Run("the byte cap cuts on a line boundary", func(t *testing.T) {
		line := strings.Repeat("z", 999)
		in := strings.Repeat(line+"\n", 400)
		got := trimDiff(in, "abc", newDiffBudget())
		shown := strings.Split(got.Text, "\n")
		if len(got.Text) > maxDiffBytes+200 || got.LinesCut == 0 || shown[0] != line || !strings.HasPrefix(shown[len(shown)-1], "[... diff cut: ") {
			t.Fatalf("LinesCut=%d len=%d", got.LinesCut, len(got.Text))
		}
		for _, l := range shown[:len(shown)-1] {
			if l != line {
				t.Fatalf("a line was cut inside: %d bytes", len(l))
			}
		}
	})
	t.Run("what is left of the budget is the smallest cap", func(t *testing.T) {
		b := &diffBudget{remaining: 50}
		got := trimDiff(strings.Repeat("+0123456789\n", 20), "abc", b)
		if !got.Shown || got.LinesCut != 16 || b.remaining != 2 {
			t.Fatalf("got %+v remaining %d", got, b.remaining)
		}
	})
	t.Run("a first line over the cap is shown cut", func(t *testing.T) {
		b := &diffBudget{remaining: 20}
		got := trimDiff("+"+strings.Repeat("é", 100)+"\n+next", "abc", b)
		if !got.Shown || !utf8.ValidString(got.Text) || got.LinesCut != 1 || !strings.HasPrefix(got.Text, "+éé") {
			t.Fatalf("got %+v", got)
		}
		// The marker says the first line was cut as well as the later lines.
		const want = "\n[... diff cut: the first line was cut, 1 more lines, sha256 abc of the whole diff ...]"
		if !got.FirstLineCut || !strings.HasSuffix(got.Text, want) {
			t.Fatalf("first-line cut not marked: %q", got.Text[len(got.Text)-60:])
		}
	})
	// Review 4a W1: when the first line is the only line, no later line makes a
	// marker, so the cut itself must.
	t.Run("a single line over the cap is cut and says so", func(t *testing.T) {
		got := trimDiff("+"+strings.Repeat("a", maxDiffBytes+10)+"\n", "abc", newDiffBudget())
		const want = "\n[... diff cut: the first line was cut, sha256 abc of the whole diff ...]"
		if !got.Shown || !got.FirstLineCut || got.LinesCut != 0 || !strings.HasSuffix(got.Text, want) || len(got.Text) != maxDiffBytes+len(want) {
			t.Fatalf("Shown=%v FirstLineCut=%v LinesCut=%d len=%d", got.Shown, got.FirstLineCut, got.LinesCut, len(got.Text))
		}
	})
	t.Run("a single line that fits is shown with no marker", func(t *testing.T) {
		got := trimDiff("+"+strings.Repeat("a", 100)+"\n", "abc", newDiffBudget())
		if got.FirstLineCut || strings.Contains(got.Text, "[...") {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a spent budget shows no text and keeps the digest", func(t *testing.T) {
		got := trimDiff("+secret\n", "abc123", &diffBudget{})
		if want := "[diff not shown: the 6 MiB diff budget of this export is spent; sha256 abc123]"; got.Shown || got.Text != want {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("many large diffs spend the budget and the later ones are replaced", func(t *testing.T) {
		b := newDiffBudget()
		in := strings.Repeat(strings.Repeat("d", 100)+"\n", 3000)
		var shown, replaced, bytesShown int
		for i := 0; i < 200; i++ {
			res := trimDiff(in, "abc", b)
			if res.Shown {
				shown++
				bytesShown += len(res.Text)
			} else {
				replaced++
			}
		}
		if shown < 20 || replaced < 150 || bytesShown > diffBudgetBytes+200*200 {
			t.Fatalf("shown=%d replaced=%d bytes=%d", shown, replaced, bytesShown)
		}
	})
}

// TestDiffDigestNotPrintedForARedactedDiff pins review 4a W7: a digest of text
// that held a redacted value would let a reader check guesses for that value, so
// no marker carries one when any redaction rule acted. Control: a diff no rule
// touched keeps its digest.
func TestDiffDigestNotPrintedForARedactedDiff(t *testing.T) {
	sumOf := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	filler := strings.Repeat("+x\n", maxDiffLines+5)
	secret := "+" + "PASS" + "WORD=hunter2\n"
	pathHit := "+open /home/bob/x\n"
	for _, tc := range []struct {
		name, in string
		redacted bool
	}{
		{"a secret assignment", secret + filler, true},
		{"a local path", pathHit + filler, true},
		{"a token shape", "+" + fakeToken("gh", "p_", 40, 1) + "\n" + filler, true},
		{"nothing to redact", "+plain\n" + filler, false},
	} {
		t.Run(tc.name+", cut by the line cap", func(t *testing.T) {
			var notes exportNotes
			res := prepareDiff(tc.in, redactOptions{}, &notes, newDiffBudget())
			if res.LinesCut == 0 {
				t.Fatalf("the diff was not cut")
			}
			if res.Hits.Any() != tc.redacted {
				t.Fatalf("Hits = %v, want any = %v", res.Hits, tc.redacted)
			}
			if got := strings.Contains(res.Text, sumOf(tc.in)); got == tc.redacted {
				t.Fatalf("digest printed = %v, want %v", got, !tc.redacted)
			}
			if tc.redacted != strings.Contains(res.Text, noDigestNote) {
				t.Fatalf("marker does not match the case: %q", res.Text[len(res.Text)-80:])
			}
		})
		t.Run(tc.name+", budget spent", func(t *testing.T) {
			res := prepareDiff(tc.in, redactOptions{}, nil, &diffBudget{})
			if res.Shown || strings.Contains(res.Text, sumOf(tc.in)) == tc.redacted || strings.Contains(res.Text, noDigestNote) != tc.redacted {
				t.Fatalf("got %q", res.Text)
			}
		})
	}
	t.Run("a first line cut with a redacted value", func(t *testing.T) {
		in := "+" + "PASS" + "WORD=hunter2 " + strings.Repeat("a", maxDiffBytes)
		res := prepareDiff(in, redactOptions{}, nil, newDiffBudget())
		want := "\n[... diff cut: the first line was cut, " + noDigestNote + " ...]"
		if !res.FirstLineCut || !strings.HasSuffix(res.Text, want) || strings.Contains(res.Text, sumOf(in)) {
			t.Fatalf("FirstLineCut=%v, marker %q", res.FirstLineCut, res.Text[len(res.Text)-100:])
		}
	})
}

// TestValueOverTheReadCapIsNotShown pins review 4a W6: a value over
// maxRedactBytes is replaced by a fixed notice in every pipeline, never shown
// and never shown unredacted, and counted. Controls: a value exactly at the cap
// is still redacted and shown.
func TestValueOverTheReadCapIsNotShown(t *testing.T) {
	tok := fakeToken("gh", "p_", 40, 2)
	over := strings.Repeat("a", maxRedactBytes) + " " + tok
	want := fmt.Sprintf("[... value of %d bytes not shown ...]", len(over))
	var notes exportNotes
	budget := newDiffBudget()
	got := map[string]string{}
	got["text"], _ = prepareText(over, redactOptions{}, &notes)
	got["output"] = prepareOutput(over, redactOptions{}, &notes).Text
	got["block"] = prepareBlock(over, maxTaskBytes, redactOptions{}, &notes).Text
	got["span"] = prepareSpan(over, redactOptions{}, &notes).Text
	diff := prepareDiff(over, redactOptions{}, &notes, budget)
	got["diff"] = diff.Text
	for name, text := range got {
		if text != want {
			t.Fatalf("%s: got %.60q (%d bytes), want %q", name, text, len(text), want)
		}
	}
	if !diff.Shown || budget.remaining != diffBudgetBytes {
		t.Fatalf("diff Shown=%v remaining=%d: the notice must cost no budget", diff.Shown, budget.remaining)
	}
	if notes.valuesTooLarge != len(got) {
		t.Fatalf("valuesTooLarge = %d, want %d", notes.valuesTooLarge, len(got))
	}
	// Control: at the cap the value is processed, so the token is redacted.
	at := strings.Repeat("a", maxRedactBytes-len(tok)-1) + " " + tok
	if len(at) != maxRedactBytes {
		t.Fatalf("test setup: len = %d", len(at))
	}
	text, info := prepareText(at, redactOptions{}, nil)
	if info.TooLarge || !strings.HasSuffix(text, " [redacted]") || fragmentLeaked(text, tok, 8) {
		t.Fatalf("a value at the cap was not redacted: TooLarge=%v", info.TooLarge)
	}
}

// ---------------------------------------------------------------------------
// Test 31's checker and its naive-renderer control
// ---------------------------------------------------------------------------

// mdLabels are the fixed labels the test documents use: headings and bullet
// names. They stand in for the writer's fixed words (design 3.4 step 5).
var mdLabels = []string{"Task", "Prompt", "File", "Query", "Glob", "Argv", "Cwd", "Output", "Diff", "Description", "Final report", "Hook error", "Grant pattern", "Model", "Endpoint", "Profile", "Worktree name", "Branch", "Unknown type", "Tool"}

var (
	mdHeading = regexp.MustCompile(`^#{1,3} (?:Kirsch session export|` + strings.Join(mdLabels, "|") + `)$`)
	mdBullet  = regexp.MustCompile(`^- (?:` + strings.Join(mdLabels, "|") + `): X$`)
	mdHTML    = regexp.MustCompile(`<[A-Za-z/!?]`)
)

// maskSpans replaces each code span in a line by "X". It reports false when a
// backtick run has no closing run of the same length, which is a literal run in
// a place the writer never leaves one.
func maskSpans(line string) (string, bool) {
	var out strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			out.WriteByte(line[i])
			i++
			continue
		}
		n := 0
		for i+n < len(line) && line[i+n] == '`' {
			n++
		}
		closed := -1
		for j := i + n; j < len(line); {
			if line[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(line) && line[j+m] == '`' {
				m++
			}
			if m == n {
				closed = j + m
				break
			}
			j += m
		}
		if closed < 0 {
			return line, false
		}
		out.WriteByte('X')
		i = closed
	}
	return out.String(), true
}

// checkExportMarkdown is a small CommonMark-subset reader. It returns one
// message per rule broken by doc, which is empty when doc is safe: every fence
// opens and closes at column 0 with a fixed info string, none opens inside
// another and exactly wantFences are found; outside a fence and a span no line
// is anything but the fixed skeleton (a blank line, a heading of mdLabels or a
// bullet of one label and one span), so no heading, list marker, quote, table,
// rule, HTML or link comes from data; no `![`, `](` or HTML tag stands outside
// code; no byte below 0x20 other than a newline (and a tab inside a fence, which
// the writer keeps as it was); and no bidi, format, separator or control rune.
func checkExportMarkdown(doc string, wantFences int) []string {
	return checkMarkdownWith(doc, wantFences, func(masked string) bool {
		return masked == "" || mdHeading.MatchString(masked) || mdBullet.MatchString(masked)
	})
}

// checkMarkdownWith is checkExportMarkdown with the skeleton given: skeleton
// reports whether a line, with its code spans masked, is one of the writer's fixed
// lines. A negative wantFences does not check the number of fences found.
func checkMarkdownWith(doc string, wantFences int, skeleton func(masked string) bool) []string {
	var bad []string
	add := func(line int, format string, args ...any) {
		bad = append(bad, fmt.Sprintf("line %d: ", line)+fmt.Sprintf(format, args...))
	}
	inFence, openLen, fences := false, 0, 0
	for i, line := range strings.Split(doc, "\n") {
		n := i + 1
		for _, r := range line {
			switch {
			case r == '\t' && inFence:
			case r < 0x20 || textsafe.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
				add(n, "forbidden character %U", r)
			}
		}
		trimmed := strings.TrimLeft(line, " ")
		run := len(trimmed) - len(strings.TrimLeft(trimmed, "`"))
		if inFence {
			// A closing fence may carry trailing spaces or tabs (CommonMark), so a
			// line that does is still a close and is not read as text inside.
			if run >= openLen && strings.Trim(trimmed[run:], " \t") == "" {
				if trimmed != line {
					add(n, "closing fence is indented")
				}
				inFence = false
			}
			continue
		}
		if run >= 3 && !strings.Contains(trimmed[run:], "`") && len(line)-len(trimmed) <= 3 {
			if trimmed != line {
				add(n, "fence not at column 0")
			}
			if info := trimmed[run:]; info != fenceText && info != fenceConsole && info != fenceDiff {
				add(n, "fence info string %q is not a fixed word", info)
			}
			inFence, openLen = true, run
			fences++
			continue
		}
		masked, ok := maskSpans(line)
		if !ok {
			add(n, "backtick run outside a span or fence")
			continue
		}
		if !skeleton(masked) {
			add(n, "line is not the fixed skeleton: %.60q", masked)
		}
		if strings.Contains(masked, "![") || strings.Contains(masked, "](") {
			add(n, "image or link outside code")
		}
		if mdHTML.MatchString(masked) {
			add(n, "HTML outside code")
		}
	}
	if inFence {
		bad = append(bad, "a fence is never closed")
	}
	if wantFences >= 0 && fences != wantFences {
		bad = append(bad, fmt.Sprintf("found %d fences, the writer wrote %d", fences, wantFences))
	}
	return bad
}

// hostile is the table of strings test 31 puts in every untrusted field. fails
// says whether the naive fenced rendering must fail the checker on it alone.
var hostile = []struct {
	name, s string
	fails   bool
}{
	{"three backticks", "```", true},
	{"four backticks", "````", true},
	{"ten backticks", strings.Repeat("`", 10), true},
	{"a fence with an info string and text", "```\nescaped\n```text", true},
	{"tildes", "~~~", false},
	{"closing details", "</details>", false},
	{"image", "![x](http://example.invalid/p.png)", false},
	{"javascript link", "[a](javascript:alert(1))", false},
	{"heading", "# heading", false},
	{"rule", "---", false},
	{"script tag", "<script>alert(1)</script>", false},
	{"carriage return", "a\rb", true},
	{"escape sequence", "\x1b[31mred\x1b[0m", true},
	{"right to left override", "a\u202eb", true},
	{"zero width space", "a\u200bb", true},
	{"line separator", "a\u2028b", true},
	{"nul", "a\x00b", true},
	{"markdown block syntax", "line1\n# h\n- item\n> q\n| t |\n1. n\n+ p\n* s", false},
	{"a backtick edge", "`edge`", false},
	{"a lone backtick line", "a\n`\nb", false},
}

// renderHostile writes one document with every label holding every hostile
// string. render turns a value into a bullet line (kind "span") or a fenced
// block (the others). It returns the document and the number of fences written.
func renderHostile(subset []string, big bool, render func(kind, label, value string) string) (string, int) {
	spanLabels := []string{"File", "Query", "Glob", "Argv", "Cwd", "Description", "Grant pattern", "Hook error", "Model", "Endpoint", "Profile", "Worktree name", "Branch", "Unknown type", "Tool"}
	fenceLabels := []struct{ kind, label string }{{fenceText, "Task"}, {fenceText, "Prompt"}, {fenceConsole, "Output"}, {fenceDiff, "Diff"}, {fenceText, "Final report"}}
	var b strings.Builder
	b.WriteString("# Kirsch session export\n\n")
	fences := 0
	for _, s := range subset {
		for _, l := range spanLabels {
			b.WriteString(render("span", l, s))
		}
		for _, f := range fenceLabels {
			b.WriteString("### " + f.label + "\n\n")
			b.WriteString(render(f.kind, f.label, s))
			b.WriteString("\n")
			fences++
		}
	}
	if big {
		huge := strings.Repeat("A", 1<<20)
		for _, f := range fenceLabels {
			b.WriteString("### " + f.label + "\n\n")
			b.WriteString(render(f.kind, f.label, huge))
			b.WriteString("\n")
			fences++
		}
	}
	return b.String(), fences
}

// realRender writes a value as the export will: prepared, trimmed, then put in
// a span or fence computed from the trimmed text.
func realRender(kind, label, value string) string {
	opts := redactOptions{}
	switch kind {
	case "span":
		return "- " + label + ": " + codeSpan(prepareSpan(value, opts, nil).Text) + "\n"
	case fenceConsole:
		return fenceBlock(kind, prepareOutput(value, opts, nil).Text)
	case fenceDiff:
		return fenceBlock(kind, prepareDiff(value, opts, nil, newDiffBudget()).Text)
	default:
		return fenceBlock(kind, prepareBlock(value, maxTaskBytes, opts, nil).Text)
	}
}

// naiveRender is the control: a raw value in a bullet and a fixed three
// backtick fence around a raw value.
func naiveRender(kind, label, value string) string {
	if kind == "span" {
		return "- " + label + ": " + value + "\n"
	}
	return "```" + kind + "\n" + value + "\n```\n"
}

// hostileStrings returns the table's strings.
func hostileStrings() []string {
	out := make([]string, len(hostile))
	for i, h := range hostile {
		out[i] = h.s
	}
	return out
}

// TestMarkdownCheckerAcceptsNeutralisedText runs the checker on documents built
// with the real helpers: every hostile string in every field, one by one and all
// at once, with a one-megabyte line in the fenced fields.
func TestMarkdownCheckerAcceptsNeutralisedText(t *testing.T) {
	for _, h := range hostile {
		t.Run(h.name, func(t *testing.T) {
			doc, fences := renderHostile([]string{h.s}, false, realRender)
			if bad := checkExportMarkdown(doc, fences); len(bad) != 0 {
				t.Fatalf("violations: %q", bad)
			}
		})
	}
	// The one-megabyte line is written into five fences, and realRender treats the
	// three text fences (Task, Prompt, Final report) the same way, so the same
	// megabyte would be prepared, redaction included, three times. Each distinct
	// (kind, value) is prepared once; every fence is still written and checked.
	prepared := map[[2]string]string{}
	memoRender := func(kind, label, value string) string {
		if len(value) < 1<<20 {
			return realRender(kind, label, value)
		}
		key := [2]string{kind, value}
		out, ok := prepared[key]
		if !ok {
			out = realRender(kind, label, value)
			prepared[key] = out
		}
		return out
	}
	doc, fences := renderHostile(hostileStrings(), true, memoRender)
	if bad := checkExportMarkdown(doc, fences); len(bad) != 0 {
		t.Fatalf("violations in the whole table: %q", bad[:min(5, len(bad))])
	}
}

// TestMarkdownCheckerRejectsNaiveRenderer is the control of design test 31: the
// same checks on a fixed three-backtick fence and a raw value in a bullet must
// fail, so the checker is known to be able to fail.
func TestMarkdownCheckerRejectsNaiveRenderer(t *testing.T) {
	doc, fences := renderHostile(hostileStrings(), false, naiveRender)
	if len(checkExportMarkdown(doc, fences)) == 0 {
		t.Fatal("the checker passed the naive renderer")
	}
	for _, h := range hostile {
		t.Run(h.name, func(t *testing.T) {
			// A fenced value alone: only the strings that attack a fence, or
			// that hold a forbidden character, fail.
			doc, fences := renderHostile([]string{h.s}, false, func(kind, label, value string) string {
				if kind == "span" {
					return ""
				}
				return naiveRender(kind, label, value)
			})
			if failed := len(checkExportMarkdown(doc, fences)) != 0; failed != h.fails {
				t.Fatalf("naive fence on %q: failed = %v, want %v", h.s, failed, h.fails)
			}
			// A raw value in a bullet fails on every string, except one that
			// is by chance a well formed span of its own.
			doc, fences = renderHostile([]string{h.s}, false, func(kind, label, value string) string {
				if kind != "span" {
					return ""
				}
				return naiveRender(kind, label, value)
			})
			if len(checkExportMarkdown(doc, fences)) == 0 && h.name != "a backtick edge" {
				t.Fatalf("naive bullet on %q passed", h.s)
			}
		})
	}
}

// TestMarkdownCheckerRules shows each rule of the checker can fail on its own,
// and that a clean document passes.
func TestMarkdownCheckerRules(t *testing.T) {
	good := "# Kirsch session export\n\n- File: `a.go`\n### Task\n\n```text\nx\n```\n"
	if bad := checkExportMarkdown(good, 1); len(bad) != 0 {
		t.Fatalf("good document failed: %q", bad)
	}
	cases := []struct {
		name, doc string
		fences    int
	}{
		{"unclosed fence", "```text\nx\n", 1},
		{"premature close", "```text\nx\n```\ny\n```\n", 1},
		{"wrong fence count", good, 2},
		{"indented opening fence", "  ```text\nx\n```\n", 1},
		{"indented closing fence", "```text\nx\n  ```\n", 1},
		{"info string not fixed", "```evil\nx\n```\n", 1},
		{"raw heading", "# Something else\n", 0},
		{"raw list item", "- not a bullet we write\n", 0},
		{"raw quote", "> quote\n", 0},
		{"raw table", "| a | b |\n", 0},
		{"raw rule", "---\n", 0},
		{"raw numbered item", "1. one\n", 0},
		{"raw plus item", "+ one\n", 0},
		{"image outside code", "- File: `a` ![x](y)\n", 0},
		{"html outside code", "- File: `a` <b>\n", 0},
		{"unbalanced span", "- File: `a\n", 0},
		{"control byte", "- File: `a\x01b`\n", 0},
		{"tab outside a fence", "- File: `a\tb`\n", 0},
		{"bidi override", "- File: `a\u202eb`\n", 0},
		{"zero width space", "- File: `a\u200bb`\n", 0},
		{"line separator", "- File: `a\u2028b`\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(checkExportMarkdown(tc.doc, tc.fences)) == 0 {
				t.Fatalf("the checker passed %q", tc.doc)
			}
		})
	}
	// A closing fence with trailing spaces closes the fence, as CommonMark reads
	// it: the heading after it is then outside a fence, and is reported.
	bad := checkExportMarkdown("```text\nx\n```  \n# Something else\n", 1)
	if len(bad) != 1 || !strings.Contains(bad[0], "line is not the fixed skeleton") {
		t.Fatalf("a closing fence with trailing spaces was not read as a close: %q", bad)
	}
	if bad := checkExportMarkdown("```text\nx\n```  \n", 1); len(bad) != 0 {
		t.Fatalf("a closing fence with trailing spaces failed: %q", bad)
	}
	// A tab inside a fence is kept as it was and is allowed.
	if bad := checkExportMarkdown("```text\na\tb\n```\n", 1); len(bad) != 0 {
		t.Fatalf("a tab in a fence failed: %q", bad)
	}
}
