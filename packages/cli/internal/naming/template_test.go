package naming

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTypedFormattingAndEscapes(t *testing.T) {
	at := time.Date(2026, 10, 22, 1, 2, 3, 123000000, time.FixedZone("JST", 9*3600))
	values := Values{
		"entry.stem": String("论文&{unchanged}"),
		"git.commit": Hash("0123456789abcdef"),
		"datetime":   Time{Time: at},
	}
	for _, test := range []struct{ source, want string }{
		{"{{{entry.stem}}}-{git.commit:8}.pdf", "{论文&{unchanged}}-01234567.pdf"},
		{"{git.commit}-{git.commit:12}", "0123456789abcdef-0123456789ab"},
		{"{datetime}", "20261022T010203"},
		{"{datetime:iso8601}", "2026-10-22T01:02:03+09:00"},
		{"{datetime:rfc3339nano}", "2026-10-22T01:02:03.123+09:00"},
		{"{datetime:go:2006-01-02 15:04:05}", "2026-10-22 01:02:03"},
		{"{datetime:go:15?04|05}", "01?02|03"},
		{"{datetime:date}-{datetime:time}-{datetime:compact}", "2026-10-22-01-02-03-20261022T010203"},
		{"plain {{braces}}", "plain {braces}"},
	} {
		t.Run(test.source, func(t *testing.T) {
			template, err := Parse(test.source)
			if err != nil {
				t.Fatal(err)
			}
			got, err := template.Render(values)
			if err != nil || got != test.want {
				t.Fatalf("got %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestConditionalFormatting(t *testing.T) {
	values := Values{
		"datetime":   Time{Time: time.Date(2026, 10, 22, 1, 2, 3, 0, time.UTC)},
		"git.commit": Hash("0123456789abcdef"),
		"label":      String("{unexpanded}"),
	}
	for _, tc := range []struct{ source, yes, no string }{
		{"{flag}", "true", "false"},
		{`paper{flag ? "-d" | ""}.pdf`, "paper-d.pdf", "paper.pdf"},
		{`{flag?"草稿"|"定稿"}`, "草稿", "定稿"},
		{`{flag ? datetime:go:15:04:05 | git.commit:8}`, "01:02:03", "01234567"},
		{`{flag ? "now" | datetime:date}`, "now", "2026-10-22"},
		{`{flag ? label | "literal"}`, "{unexpanded}", "literal"},
		{`{flag ? "a?|b" | "say \"no\""}`, "a?|b", `say "no"`},
		{`{{flag}}{flag ? "-d" | ""}`, "{flag}-d", "{flag}"},
	} {
		template, err := Parse(tc.source)
		if err != nil {
			t.Fatalf("%q: %v", tc.source, err)
		}
		for flag, want := range map[Bool]string{true: tc.yes, false: tc.no} {
			values["flag"] = flag
			got, err := template.Render(values)
			if err != nil || got != want {
				t.Errorf("%q with flag=%t: got %q, %v, want %q", tc.source, flag, got, err, want)
			}
		}
	}
}

func TestConditionalDependenciesAndLazyEvaluation(t *testing.T) {
	template, err := Parse(`{name}{flag ? label | missing}{flag ? "!" | id:bad}{id:2}{name}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(template.Variables()); got != "[name flag label missing id]" {
		t.Fatalf("conditional dependencies: %s", got)
	}
	values := Values{"name": String("a"), "label": String("b"), "id": Hash("abcd"), "flag": Bool(true)}
	if got, err := template.Render(values); err != nil || got != "ab!aba" {
		t.Fatalf("unselected branch affected output: %q, %v", got, err)
	}
	values["flag"] = Bool(false)
	if _, err := template.Render(values); err == nil {
		t.Fatal("accepted a missing variable in the selected branch")
	}
	values["missing"] = String("b")
	if _, err := template.Render(values); err == nil {
		t.Fatal("accepted an invalid format in the selected branch")
	}
}

func TestInvalidConditions(t *testing.T) {
	for _, source := range []string{
		`{? "yes" | "no"}`, `{flag ? "yes"}`, `{flag ? | "no"}`, `{flag ? "yes" | }`,
		`{flag ? a | b | c}`, `{flag ? a ? b | c}`, `{flag ? a | {b}}`, `{flag ? (a) | b}`,
		`{flag ? a | b:}`, `{flag ? a | "b" c}`, `{flag ? "a | b}`, `{flag ? "\q" | b}`,
		`{flag ? "\x00" | b}`, `{flag ? a | "\xff"}`, `{flag ? "a" : "b"}`,
	} {
		if _, err := Parse(source); err == nil {
			t.Errorf("accepted invalid conditional %q", source)
		}
	}
	template, err := Parse(`{flag ? "a" | "b"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, values := range []Values{nil, {"flag": String("true")}, {"flag": Hash("1")}} {
		if _, err := template.Render(values); err == nil {
			t.Errorf("accepted a missing or non-boolean condition: %v", values)
		}
	}
	if _, err := Bool(true).Format("if:-d"); err == nil {
		t.Fatal("conditionals must not be interpreted as boolean formats")
	}
}

func TestStrictGrammarAndFormats(t *testing.T) {
	for _, source := range []string{"{", "}", "{}", "{a:}", "{a..b}", "{a b}", "{x:{y}}", "{.a}", "{1a}", "\x00", string([]byte{255}), strings.Repeat("x", MaxBytes+1)} {
		if _, err := Parse(source); err == nil {
			t.Errorf("accepted invalid template %q", source[:min(len(source), 30)])
		}
	}
	values := Values{"s": String("x"), "h": Hash("abcd1234"), "t": Time{Time: time.Now()}}
	for _, source := range []string{"{missing}", "{s:8}", "{h:0}", "{h:-1}", "{h:+2}", "{h:9}", "{h:short}", "{t:iso860}", "{t:20060102}", "{t:go:}"} {
		template, err := Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := template.Render(values); err == nil {
			t.Errorf("accepted invalid format %q", source)
		}
	}
}

type customValue string

func (v customValue) Format(spec string) (string, error) { return string(v) + ":" + spec, nil }

func TestDependenciesAndCustomValuesAreIndependentOfCLI(t *testing.T) {
	template, err := Parse("{custom.part:a:b}/{custom.part}/{other}")
	if err != nil {
		t.Fatal(err)
	}
	names := template.Variables()
	if fmt.Sprint(names) != "[custom.part other]" {
		t.Fatal(names)
	}
	names[0] = "changed"
	if template.Variables()[0] != "custom.part" {
		t.Fatal("mutable dependency list")
	}
	values := Values{"custom.part": customValue("value"), "other": String("end")}
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			got, err := template.Render(values)
			if err != nil || got != "value:a:b/value:/end" {
				t.Errorf("render: %q %v", got, err)
			}
		})
	}
	workers.Wait()
}

func TestOutputLimitIncludesLiteralAndExpandedBytes(t *testing.T) {
	values := Values{"s": String(strings.Repeat("x", MaxBytes/2)), "flag": Bool(false)}
	for _, source := range []string{"x{s}{s}", `x{s}{flag ? "" | s}`} {
		template, err := Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := template.Render(values); err == nil {
			t.Fatalf("unbounded output from %q", source)
		}
	}
}

func FuzzTemplateGrammar(f *testing.F) {
	for _, source := range []string{
		"{s}", "{{{s}}}", "{s:go:15:04}", "x}", "{{}",
		`{flag ? s | ""}`, `{flag ? "\"|" | s}`, `{flag ? s | {s}}`, `{flag ? "unterminated}`,
	} {
		f.Add(source)
	}
	f.Fuzz(func(t *testing.T, source string) {
		template, err := Parse(source)
		if err != nil {
			return
		}
		output, err := template.Render(Values{"s": String("{s}"), "flag": Bool(true)})
		if err == nil && len(output) > MaxBytes {
			t.Fatal("output limit bypassed")
		}
	})
}
