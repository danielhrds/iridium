package exportqueue_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/exportqueue"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func timestamp(seconds int64) domain.Timestamp {
	return domain.Timestamp{Ticks: seconds, TimeBase: domain.Rational{Numerator: 1, Denominator: 1}}
}

func editedInput(directory string) exportqueue.Input {
	duration := timestamp(120)
	return exportqueue.Input{
		Request: domain.ExportRequest{
			Project: domain.Project{
				Assets: []domain.Asset{{ID: "source", Path: filepath.Join(directory, "game espaço 試験.mkv"), Duration: &duration,
					Streams: []domain.Stream{{Index: 0, Kind: domain.VideoStream, Codec: "av1"}, {Index: 2, Kind: domain.AudioStream, Codec: "aac", Title: "Game"}, {Index: 5, Kind: domain.AudioStream, Codec: "aac", Title: "Microphone"}}}},
				Clips: []domain.Clip{
					{ID: "later", AssetID: "source", Range: domain.TimeRange{Start: timestamp(30), End: timestamp(40)}, MutedAudio: []int{2}, AudioGains: []domain.AudioGain{{Stream: 5, Decibels: -3}}},
					{ID: "earlier", AssetID: "source", Range: domain.TimeRange{Start: timestamp(10), End: timestamp(20)}, MutedAudio: []int{5}},
				},
			},
			VideoStream: 0, AudioStreams: []int{5, 2},
			ExternalAudio: []domain.AudioSlice{
				{Path: filepath.Join(directory, "music.wav"), Stream: 0, Start: time.Second, End: 4 * time.Second, Position: 3 * time.Second, Track: 7, GainDB: -2},
				{Path: filepath.Join(directory, "music.wav"), Stream: 0, Start: 4 * time.Second, End: 6 * time.Second, Position: 22 * time.Second, Track: 7, Muted: true},
			},
			Settings: domain.ExportSettings{Mode: domain.Reencode, Container: domain.MKV,
				FrameRate: &domain.Rational{Numerator: 60000, Denominator: 1001}, MaxBytes: new(int64(20_000_000)),
				Audio: domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo", Average: true},
				Video: domain.VideoTransform{ApplyCrop: true, Crop: domain.VideoCrop{Left: 5, Top: 7, Right: 119, Bottom: 73}, QuarterTurns: 1, FlipH: true}},
		},
		Profile: reencode.Profile{Name: "Custom", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 23, Speed: "veryfast", AudioEncoder: "aac", AudioKbps: 160,
			Resolution: reencode.Resolution{Width: 1280, Height: 720}, ScaleMode: videogeometry.Fill},
		Destination: filepath.Join(directory, "output.mkv"),
	}
}

func mutateInput(input *exportqueue.Input) {
	r := &input.Request
	r.Project.Assets[0].ID, r.Project.Assets[0].Path = "changed", "missing"
	r.Project.Assets[0].Duration.Ticks = 1
	r.Project.Assets[0].Streams[0].Index = 99
	r.Project.Assets[0].Streams[1].Title = "changed"
	r.Project.Clips[0].Range.End.Ticks = 1
	r.Project.Clips[0].MutedAudio[0] = 99
	r.Project.Clips[0].AudioGains[0].Decibels = 12
	r.Project.Clips[1].ID = "changed"
	r.Project.Clips[1].MutedAudio[0] = 99
	r.AudioStreams[0] = 99
	r.ExternalAudio[0].Path, r.ExternalAudio[0].GainDB = "missing", 12
	r.ExternalAudio[1].Position, r.ExternalAudio[1].Muted = 0, false
	r.Settings.FrameRate.Numerator = 24
	*r.Settings.MaxBytes = 1
	r.Settings.Audio.Layout = "mono"
	r.Settings.Video.QuarterTurns = 3
	input.Profile.Speed, input.Profile.Resolution = "slow", reencode.Resolution{}
	input.Destination = "changed.mp4"
}

func TestJobOwnsItsInput(t *testing.T) {
	directory := t.TempDir()
	input, expected := editedInput(directory), editedInput(directory)
	job, err := exportqueue.NewJob(1, input)
	if err != nil {
		t.Fatal(err)
	}
	mutateInput(&input)
	first := job.CopyInput()
	if !reflect.DeepEqual(first, expected) {
		t.Fatal("changes to the editor input reached the queued export")
	}
	mutateInput(&first)
	if !reflect.DeepEqual(job.CopyInput(), expected) {
		t.Fatal("changes through a returned input reached the queued export")
	}
	if status := job.Status(); status != (exportqueue.Status{ID: 1, State: exportqueue.Pending}) {
		t.Fatalf("unexpected initial state: %+v", status)
	}
}

func TestJobFreezesRelativePaths(t *testing.T) {
	directory := t.TempDir()
	first, second := filepath.Join(directory, "first"), filepath.Join(directory, "second")
	for _, path := range []string{first, second} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(first)
	job, err := exportqueue.NewJob(1, editedInput("."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(second)
	if !reflect.DeepEqual(job.CopyInput(), editedInput(first)) {
		t.Fatal("a working-directory change changed the queued media paths or destination")
	}
}

func inputForMode(directory string, mode domain.ExportMode) exportqueue.Input {
	input := editedInput(directory)
	input.Request.Settings.Mode = mode
	if mode == domain.Reencode {
		return input
	}
	input.Request.Settings.FrameRate, input.Request.Settings.MaxBytes = nil, nil
	input.Request.Settings.Video = domain.VideoTransform{}
	input.Profile.Resolution = reencode.Resolution{}
	if mode == domain.StreamCopy {
		input.Profile = reencode.Profile{}
		input.Request.Settings.Audio = domain.AudioOutput{}
		input.Request.ExternalAudio = nil
		for i := range input.Request.Project.Clips {
			input.Request.Project.Clips[i].MutedAudio = nil
			input.Request.Project.Clips[i].AudioGains = nil
		}
	}
	return input
}

func TestJobExportModes(t *testing.T) {
	directory := t.TempDir()
	for _, mode := range []domain.ExportMode{domain.StreamCopy, domain.Reencode, domain.Hybrid} {
		input := inputForMode(directory, mode)
		job, err := exportqueue.NewJob(1, input)
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if !reflect.DeepEqual(job.CopyInput(), input) {
			t.Fatalf("%s settings were altered by the snapshot", mode)
		}
	}
}

func TestJobSizeLimitRequiresSupportedEncoder(t *testing.T) {
	for _, encoder := range []string{"h264_nvenc", "hevc_nvenc", "av1_nvenc", "h264_amf", "hevc_amf", "av1_amf"} {
		t.Run(encoder, func(t *testing.T) {
			input := editedInput(t.TempDir())
			input.Profile.VideoEncoder, input.Profile.Speed = encoder, "balanced"
			if _, err := exportqueue.NewJob(1, input); !errors.Is(err, reencode.ErrSizeLimitEncoder) {
				t.Fatalf("GPU limit was not rejected before enqueue: %v", err)
			}
			if input.Profile.VideoEncoder != encoder {
				t.Fatal("invalid job was silently converted")
			}
			cpu, ok := input.Profile.SizeLimitEncoder()
			if !ok {
				cpu = "libx264"
			}
			input.Profile.VideoEncoder, input.Profile.Speed = cpu, "medium"
			job, err := exportqueue.NewJob(1, input)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(job.CopyInput(), input) {
				t.Fatal("size-controlled job did not capture the chosen CPU settings")
			}
		})
	}
}

func TestInvalidJobInput(t *testing.T) {
	directory := t.TempDir()
	for _, test := range []struct {
		name   string
		change func(*exportqueue.Input)
	}{
		{"empty destination", func(i *exportqueue.Input) { i.Destination = "" }},
		{"null destination", func(i *exportqueue.Input) { i.Destination = "bad\x00.mkv" }},
		{"wrong container extension", func(i *exportqueue.Input) { i.Destination = filepath.Join(directory, "output.mp4") }},
		{"invalid edit", func(i *exportqueue.Input) { i.Request.Project.Clips = nil; i.Request.ExternalAudio = nil }},
		{"invalid profile", func(i *exportqueue.Input) { i.Profile.Speed = "unknown" }},
		{"null audio path", func(i *exportqueue.Input) {
			for n := range i.Request.ExternalAudio {
				i.Request.ExternalAudio[n].Path = "bad\x00.wav"
			}
		}},
		{"copy with resize", func(i *exportqueue.Input) {
			*i = inputForMode(directory, domain.StreamCopy)
			i.Profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
		}},
		{"hybrid with resize", func(i *exportqueue.Input) {
			*i = inputForMode(directory, domain.Hybrid)
			i.Profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := editedInput(directory)
			test.change(&input)
			if job, err := exportqueue.NewJob(1, input); err == nil || job != nil {
				t.Fatal("invalid input created a pending job")
			}
		})
	}
	if _, err := exportqueue.NewJob(0, editedInput(directory)); err == nil {
		t.Fatal("zero job ID was accepted")
	}
}

func TestJobLifecycle(t *testing.T) {
	directory := t.TempDir()
	for _, test := range []struct {
		name    string
		running bool
		end     exportqueue.State
	}{
		{"cancel pending", false, exportqueue.Cancelled},
		{"complete", true, exportqueue.Completed},
		{"fail", true, exportqueue.Failed},
		{"cancel running", true, exportqueue.Cancelled},
	} {
		t.Run(test.name, func(t *testing.T) {
			job, err := exportqueue.NewJob(1, editedInput(directory))
			if err != nil {
				t.Fatal(err)
			}
			if err := job.Complete(); !errors.Is(err, exportqueue.ErrInvalidTransition) {
				t.Fatalf("pending completion: %v", err)
			}
			if err := job.Fail(errors.New("disk full")); !errors.Is(err, exportqueue.ErrInvalidTransition) {
				t.Fatalf("pending failure: %v", err)
			}
			if test.running {
				if err := job.Start(); err != nil {
					t.Fatal(err)
				}
				if err := job.Start(); !errors.Is(err, exportqueue.ErrInvalidTransition) {
					t.Fatalf("second start: %v", err)
				}
				if err := job.Fail(nil); err == nil || job.Status().State != exportqueue.Running {
					t.Fatal("missing failure diagnostic changed job state")
				}
			}
			var finish error
			want := exportqueue.Status{ID: 1, State: test.end}
			switch test.end {
			case exportqueue.Completed:
				finish = job.Complete()
			case exportqueue.Cancelled:
				finish = job.Cancel()
			case exportqueue.Failed:
				finish, want.Error = job.Fail(errors.New("disk full")), "disk full"
			}
			if finish != nil || job.Status() != want {
				t.Fatalf("terminal state: %+v, %v", job.Status(), finish)
			}
			for _, operation := range []func() error{job.Start, job.Complete, job.Cancel, func() error { return job.Fail(errors.New("late failure")) }} {
				if err := operation(); !errors.Is(err, exportqueue.ErrInvalidTransition) || job.Status() != want {
					t.Fatalf("late result overwrote terminal state: %+v, %v", job.Status(), err)
				}
			}
		})
	}
}

func TestJobConcurrentCompletion(t *testing.T) {
	directory := t.TempDir()
	job, err := exportqueue.NewJob(1, editedInput(directory))
	if err != nil {
		t.Fatal(err)
	}
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	var workers sync.WaitGroup
	start := make(chan struct{})
	for _, finish := range []func() error{job.Complete, job.Cancel, func() error { return job.Fail(errors.New("disk full")) }} {
		workers.Go(func() {
			<-start
			if err := finish(); err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, exportqueue.ErrInvalidTransition) {
				t.Error(err)
			}
		})
	}
	workers.Go(func() {
		<-start
		for range 100 {
			status := job.Status()
			if status.State == exportqueue.Failed && status.Error != "disk full" || status.State != exportqueue.Failed && status.Error != "" {
				t.Error("inconsistent state/error snapshot")
			}
			input := job.CopyInput()
			mutateInput(&input)
		}
	})
	close(start)
	workers.Wait()
	if accepted.Load() != 1 || job.Status().State == exportqueue.Running {
		t.Fatalf("terminal transitions accepted=%d state=%+v", accepted.Load(), job.Status())
	}
	if !reflect.DeepEqual(job.CopyInput(), editedInput(directory)) {
		t.Fatal("concurrent readers changed the immutable export input")
	}
}

func BenchmarkJobSnapshot(b *testing.B) {
	job, err := exportqueue.NewJob(1, editedInput(b.TempDir()))
	if err != nil {
		b.Fatal(err)
	}
	b.Run("status", func(b *testing.B) {
		for b.Loop() {
			_ = job.Status()
		}
	})
	b.Run("input", func(b *testing.B) {
		for b.Loop() {
			_ = job.CopyInput()
		}
	})
}
