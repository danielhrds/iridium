package desktop

import (
	"fmt"
	"math"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/source"
)

type timelineAudioTrack struct {
	stream         int
	rate, channels int
	label, detail  string
}

func (u *timelineControls) syncAudioTracks(state source.State) {
	if state.Loading || u.audioGeneration == state.Generation {
		return
	}
	u.audioGeneration = state.Generation
	u.audioPath = state.Path
	u.audioTracks = u.audioTracks[:0]
	for _, stream := range state.Metadata.Streams {
		if stream.Audio == nil {
			continue
		}
		name := strings.Join(strings.Fields(stream.Title), " ")
		if name == "" {
			name = fmt.Sprintf("Audio #%d", stream.Index)
		}
		track := timelineAudioTrack{
			stream:   stream.Index,
			channels: stream.Audio.Channels,
			label:    fmt.Sprintf("A%d  %s", len(u.audioTracks)+1, name),
			detail:   name + "\n" + streamDescription(stream),
		}
		if stream.Audio.SampleRate != nil {
			track.rate = int(*stream.Audio.SampleRate)
		}
		u.audioTracks = append(u.audioTracks, track)
	}
}

type timelineAudioRows struct {
	top, height float32
	first, last int
}

func (rows timelineAudioRows) y(index int) float32 {
	return rows.top + float32(index)*rows.height
}

func (rows *timelineAudioRows) clip(minY, maxY float32, count int) {
	rows.first = min(count, max(0, int(math.Floor(float64((minY-rows.top)/rows.height)))))
	rows.last = min(count, max(rows.first, int(math.Ceil(float64((maxY-rows.top)/rows.height)))))
}

func drawTimelineAudioLabels(draw *imgui.DrawList, tracks []timelineAudioTrack, rows timelineAudioRows, x, left, right float32) {
	border := imgui.ColorU32Col(imgui.ColBorder)
	text := imgui.ColorU32Col(imgui.ColText)
	baseline := (rows.height - imgui.TextLineHeight()) / 2
	draw.PushClipRectV(imgui.Vec2{X: x, Y: rows.y(rows.first)}, imgui.Vec2{X: left - 3, Y: rows.y(rows.last)}, true)
	for index := rows.first; index < rows.last; index++ {
		y := rows.y(index) + baseline
		draw.AddTextVec2(imgui.Vec2{X: x + 3, Y: y}, text, tracks[index].label)
	}
	draw.PopClipRect()
	for index := rows.first; index < rows.last; index++ {
		y := rows.y(index)
		draw.AddLine(imgui.Vec2{X: x, Y: y}, imgui.Vec2{X: right, Y: y}, border)
	}
}

func (rows timelineAudioRows) drawClip(draw *imgui.DrawList, x1, x2 float32, color uint32) {
	for index := rows.first; index < rows.last; index++ {
		y := rows.y(index)
		draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 3}, imgui.Vec2{X: x2, Y: y + rows.height - 3}, color)
	}
}
