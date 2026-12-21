package main

import (
	"context"
	tv "github.com/beamfall/plugin-livetv"
	"github.com/beamfall/plugin-livetv/viewingorder"
	"syscall/js"
	"time"
)

func values(v js.Value) []string {
	var out []string
	for i := 0; i < v.Length(); i++ {
		out = append(out, v.Index(i).String())
	}
	return out
}

func main() {
	js.Global().Set("beamfallVirtualOrder", js.FuncOf(func(_ js.Value, args []js.Value) any {
		reason := viewingorder.Recommendation(args[0].String(), args[1].String(), values(args[2]))
		return map[string]any{"independent": viewingorder.AnyEpisode(reason), "reason": reason}
	}))
	js.Global().Set("beamfallVirtualSourceMode", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return tv.VirtualSourceMode(values(args[0]), values(args[1]))
	}))
	js.Global().Set("beamfallVirtualTune", js.FuncOf(func(_ js.Value, args []js.Value) any {
		w := tv.VirtualWindow{Epoch: time.Unix(0, 0), Repeat: true}
		for i := 0; i < args[0].Length(); i++ {
			v := args[0].Index(i)
			w.Items = append(w.Items, tv.VirtualItem{MediaID: v.Get("id").String(), Title: v.Get("title").String(), Duration: time.Duration(v.Get("duration").Float() * 1e9)})
		}
		p := tv.VirtualProvider(func(context.Context, string, string) (tv.VirtualWindow, error) { return w, nil })
		t, e := p.Tune(context.Background(), "viewer", args[2].String(), time.UnixMilli(int64(args[1].Float())))
		if e != nil {
			return nil
		}
		slots := []any{}
		for i, s := range t.Guide {
			slots = append(slots, map[string]any{"id": t.Queue[i%len(t.Queue)], "start": s.Start.UnixMilli(), "end": s.End.UnixMilli(), "title": s.Title})
		}
		return map[string]any{"slots": slots, "offset": t.Offset.Seconds()}
	}))
	select {}
}
