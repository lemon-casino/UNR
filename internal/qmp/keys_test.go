package qmp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestStrokesMapsUSLayout(t *testing.T) {
	got, err := Strokes("sh /Volumes/A_b.sh\r\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []Stroke{
		{Key: "s"}, {Key: "h"}, {Key: "spc"}, {Key: "slash"},
		{Key: "v", Shift: true}, {Key: "o"}, {Key: "l"}, {Key: "u"}, {Key: "m"}, {Key: "e"}, {Key: "s"},
		{Key: "slash"}, {Key: "a", Shift: true}, {Key: "minus", Shift: true}, {Key: "b"},
		{Key: "dot"}, {Key: "s"}, {Key: "h"}, {Key: "ret"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestStrokesCoversPrintableASCII(t *testing.T) {
	for r := rune(0x20); r < 0x7f; r++ {
		if _, ok := StrokeFor(r); !ok {
			t.Errorf("no key for %q", r)
		}
	}
}

func TestStrokesRefusesWholeTextOnUntypeable(t *testing.T) {
	_, err := Strokes("echo 你好")
	var ue *UntypeableError
	if !errors.As(err, &ue) || ue.Rune != '你' || ue.Pos != 6 {
		t.Fatalf("err = %v", err)
	}
	if _, err := Strokes(strings.Repeat("a", MaxTypedRunes+1)); err == nil {
		t.Fatal("over-long text accepted")
	}
}

type recorder struct {
	events []string
	failAt int
}

func (r *recorder) Execute(command string, args any) error {
	if r.failAt > 0 && len(r.events) >= r.failAt {
		r.failAt = 0 // fail once; the cleanup that follows goes through
		return errors.New("boom")
	}
	for _, ev := range args.(map[string]any)["events"].([]map[string]any) {
		d := ev["data"].(map[string]any)
		dir := "up"
		if d["down"].(bool) {
			dir = "down"
		}
		r.events = append(r.events, d["key"].(map[string]any)["data"].(string)+" "+dir)
	}
	return nil
}

func TestTypeStrokesHoldsShiftAcrossCapitals(t *testing.T) {
	s, _ := Strokes("ABc")
	r := &recorder{}
	if err := TypeStrokes(context.Background(), r, s, 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	want := "shift down,a down,a up,b down,b up,shift up,c down,c up"
	if got := strings.Join(r.events, ","); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestTypeStrokesReleasesShiftOnError(t *testing.T) {
	s, _ := Strokes("AB")
	r := &recorder{failAt: 3} // shift down, a down, a up, then fail
	if err := TypeStrokes(context.Background(), r, s, 0, 0, nil); err == nil {
		t.Fatal("want error")
	}
	if last := r.events[len(r.events)-1]; last != "shift up" {
		t.Fatalf("shift left down: %v", r.events)
	}
}

func TestPressComboAndCleanup(t *testing.T) {
	r := &recorder{}
	if err := PressCombo(context.Background(), r, 0, "v", "meta_l"); err != nil {
		t.Fatal(err)
	}
	want := "meta_l down,v down,v up,meta_l up"
	if got := strings.Join(r.events, ","); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}

	// Failure after meta_l down + v down must release both v and meta_l.
	r2 := &recorder{failAt: 2}
	if err := PressCombo(context.Background(), r2, 0, "v", "meta_l"); err == nil {
		t.Fatal("want error")
	}
	if got := strings.Join(r2.events, ","); !strings.HasSuffix(got, "v up,meta_l up") {
		t.Fatalf("keys left down: %s", got)
	}
}

func TestPressComboWithRelease(t *testing.T) {
	t.Run("releases source mods before pressing target combo", func(t *testing.T) {
		r := &recorder{}
		if err := PressComboWithRelease(context.Background(), r, 0, []string{"ctrl"}, []string{"shift", "meta_l"}, "z"); err != nil {
			t.Fatal(err)
		}
		want := "ctrl up,shift down,meta_l down,z down,z up,meta_l up,shift up"
		if got := strings.Join(r.events, ","); got != want {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	})

	t.Run("supports modifier-only tap and single key", func(t *testing.T) {
		r1 := &recorder{}
		if err := PressComboWithRelease(context.Background(), r1, 0, nil, []string{"meta_l"}, ""); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(r1.events, ","); got != "meta_l down,meta_l up" {
			t.Fatalf("got %s", got)
		}
		r2 := &recorder{}
		if err := PressComboWithRelease(context.Background(), r2, 0, nil, nil, "f13"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(r2.events, ","); got != "f13 down,f13 up" {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("releases held target keys on failure", func(t *testing.T) {
		r := &recorder{failAt: 3} // ctrl up, meta_l down, c down -> fail on c up
		if err := PressComboWithRelease(context.Background(), r, 0, []string{"ctrl"}, []string{"meta_l"}, "c"); err == nil {
			t.Fatal("expected error")
		}
		if got := strings.Join(r.events, ","); !strings.HasSuffix(got, "c up,meta_l up") {
			t.Fatalf("keys left down: %s", got)
		}
	})
}

func TestDialAndExecuteAgainstMockQMP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, `{"QMP":{"version":{}}}`+"\r\n")
		sc := bufio.NewScanner(c)
		var cmds []string
		for sc.Scan() {
			var req struct{ Execute string }
			_ = json.Unmarshal(sc.Bytes(), &req)
			cmds = append(cmds, req.Execute)
			if req.Execute == "bad" {
				fmt.Fprint(c, `{"error":{"class":"GenericError","desc":"nope"}}`+"\r\n")
				continue
			}
			fmt.Fprint(c, `{"event":"RTC_CHANGE","data":{}}`+"\r\n"+`{"return":{}}`+"\r\n")
		}
		got <- cmds
	}()

	q, err := Dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Execute("input-send-event", map[string]any{"events": []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := q.Execute("bad", nil); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
	q.Close()
	if cmds := <-got; strings.Join(cmds, ",") != "qmp_capabilities,input-send-event,bad" {
		t.Fatalf("server saw %v", cmds)
	}
}
