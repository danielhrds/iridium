package testmedia

import (
	"context"
	"fmt"
	"image"
	"testing"

	"video-editor/internal/ffmpeg"
)

type ColorFixture struct {
	Name, Path, Matrix string
	Size               image.Point
	RGB                [3]int
}

func CreateYUVColorFixtures(t *testing.T, ctx context.Context, w *ffmpeg.Workspace, executable string) []ColorFixture {
	t.Helper()

	// The expected RGB values use limited-range Y=155, Cb=66 and Cr=64.
	// BT.601 uses Kr=0.299 and Kb=0.114. BT.709 uses 0.2126 and 0.0722.
	fixtures := []ColorFixture{
		{Name: "hd-untagged", Size: image.Pt(1280, 720), RGB: [3]int{47, 209, 31}},
		{Name: "sd-untagged", Size: image.Pt(640, 480), RGB: [3]int{60, 238, 37}},
		{Name: "hd-bt470bg", Matrix: "bt470bg", Size: image.Pt(1280, 720), RGB: [3]int{60, 238, 37}},
	}
	for i := range fixtures {
		fixture := &fixtures[i]
		filter := fmt.Sprintf("nullsrc=s=%dx%d:r=30,geq=lum=155:cb=66:cr=64", fixture.Size.X, fixture.Size.Y)
		args := []string{"-f", "lavfi", "-i", filter, "-t", "1", "-c:v", "libx264", "-threads", "2", "-qp", "0", "-pix_fmt", "yuv420p"}
		if fixture.Matrix != "" {
			args = append(args, "-colorspace", fixture.Matrix)
		}
		source, err := w.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: args, OutputName: fixture.Name + ".mp4"})
		if err != nil {
			t.Fatal(err)
		}
		fixture.Path = source.OutputPath
	}
	return fixtures
}
