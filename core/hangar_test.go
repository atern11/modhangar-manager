package core

import (
	"reflect"
	"strings"
	"testing"
)

func TestHangarThereAndBack(t *testing.T) {
	in := []HangarMod{{"a-4e-c", "2.3.0"}, {"su-35s", ""}, {"raro", "1.0 (beta) + b2 & más"}}
	s := WriteHangar(in)
	// The browser is opened by a library that refuses these.
	if strings.ContainsAny(s, " ;|`$\\<>*{}[]()~!") {
		t.Fatal(s)
	}
	for _, before := range []string{"https://modhangar.com/es/hangar/#", "modhangar://hangar?", "modhangar://hangar/?", "Mi hangar\nhttps://modhangar.com/hangar#"} {
		out, ok := ReadHangar(before + s + "&r=otro&o=f-104")
		if !ok || !reflect.DeepEqual(in, out) {
			t.Fatal(before, out)
		}
	}
}

func TestHangarCommaInVersion(t *testing.T) {
	out, _ := ReadHangar("#" + WriteHangar([]HangarMod{{"uno", "1,2@3"}, {"dos", ""}}))
	if !reflect.DeepEqual(out, []HangarMod{{"uno", "1 2 3"}, {"dos", ""}}) {
		t.Fatal(out)
	}
}

func TestHangarOddLinks(t *testing.T) {
	// As the site writes it, and as some chats leave it.
	out, ok := ReadHangar("https://modhangar.com/hangar/#h=a-4e-c%402.3.0%2Cf-35%401.0%20%28x%29")
	if !ok || !reflect.DeepEqual(out, []HangarMod{{"a-4e-c", "2.3.0"}, {"f-35", "1.0 (x)"}}) {
		t.Fatal(out)
	}
	if out, ok := ReadHangar(`modhangar://hangar?h=../../x,C:\y,ok,ok,A" --wait`); !ok || !reflect.DeepEqual(out, []HangarMod{{"ok", ""}}) {
		t.Fatal(out)
	}
	for _, s := range []string{"", "https://modhangar.com/es/mods/f-35/", "hola"} {
		if _, ok := ReadHangar(s); ok {
			t.Fatal(s)
		}
	}
	if out, _ := ReadHangar("#h=" + strings.Repeat("a,", 9) + strings.Join(many(500), ",")); len(out) > hangarMax {
		t.Fatal(len(out))
	}
}

func many(n int) (l []string) {
	for i := 0; i < n; i++ {
		l = append(l, "m"+strings.Repeat("x", i))
	}
	return
}
