package web

import "testing"

func TestBlurbKeepsParagraphsAndNoMarkup(t *testing.T) {
	for in, want := range map[string]string{
		"<p>Первый.<br/>Строка.</p><p>Второй &amp; всё.</p>":                       "<p>Первый.<br>Строка.</p><p>Второй &amp; всё.</p>",
		"<div>A</div><script>alert(1)</script><p onclick=\"x\">B <b>жирно</b></p>": "<p>A</p><p>B жирно</p>",
		"Простой текст.\n\nВторой абзац <x>":                                       "<p>Простой текст.</p><p>Второй абзац</p>",
		"a < b": "<p>a &lt; b</p>",
	} {
		if got := string(blurb(in)); got != want {
			t.Errorf("blurb(%q)\n got %s\nwant %s", in, got, want)
		}
	}
}
