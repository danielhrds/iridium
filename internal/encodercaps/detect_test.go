package encodercaps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
)

func TestEncoderInventoryRequiresValidation(t *testing.T) {
	compiled := []mediatools.Capability{{Name: "libx264", Flags: "V....."}, {Name: "libx265", Flags: "V....."}, {Name: "av1_amf", Flags: "V....."}}
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			calls := make(map[string]int)
			results, err := checkEncoders(context.Background(), compiled, platform, nil, func(_ context.Context, encoder Encoder) error {
				calls[encoder.Name]++
				if encoder.Hardware {
					return errors.New("driver initialization failed: " + strings.Repeat("x", diagnosticLimit*2))
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range results {
				if !result.Compiled {
					if result.Available || result.Reason == "" || calls[result.Name] != 0 {
						t.Fatal("uncompiled encoder was tested or offered:", result)
					}
					continue
				}
				if !result.Hardware {
					if !result.Available || calls[result.Name] != 1 {
						t.Fatal("software fallback was not validated:", result)
					}
					continue
				}
				if result.Available || result.Reason == "" {
					t.Fatal("compiled hardware was treated as operational:", result)
				}
				if platform == "windows" && (calls[result.Name] != 1 || !strings.HasPrefix(result.Reason, "driver initialization failed") || len(result.Reason) > diagnosticLimit+len(" (truncated)")) {
					t.Fatal("hardware failure diagnostic was not bounded:", result)
				}
				if platform != "windows" && calls[result.Name] != 0 {
					t.Fatal("unsupported-platform GPU test ran")
				}
			}
		})
	}
}

func TestDecodedSampleRejectsChangedGeometryAndIncompleteFrames(t *testing.T) {
	valid := "#dimensions 0: 640x360\n" + strings.Repeat("0, 0, 0, 1, 345600, checksum\n", sampleFrames)
	for _, test := range []struct {
		name, data string
		valid      bool
	}{
		{"decoded geometry", valid, true},
		{"wrong geometry", strings.Replace(valid, "640x360", "640x362", 1), false},
		{"missing frame", strings.TrimSuffix(valid, "0, 0, 0, 1, 345600, checksum\n"), false},
		{"oversized report", strings.Repeat("x", decodedSampleLimit+1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sample.framehash")
			if err := os.WriteFile(path, []byte(test.data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := validateDecodedSample(path); (err == nil) != test.valid {
				t.Fatalf("validation: %v", err)
			}
		})
	}
}

func TestDetectionCancellationAndCleanupFailureAbort(t *testing.T) {
	for _, failure := range []error{context.Canceled, ffmpeg.ErrCleanup} {
		t.Run(failure.Error(), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			results, err := checkEncoders(ctx, []mediatools.Capability{{Name: "libx264", Flags: "V....."}, {Name: "libx265", Flags: "V....."}}, "windows", nil, func(context.Context, Encoder) error {
				calls++
				if errors.Is(failure, context.Canceled) {
					cancel()
				}
				return failure
			})
			if !errors.Is(err, failure) || results != nil || calls != 1 {
				t.Fatalf("partial detection published or cleanup failure hidden: %v, %+v, calls %d", err, results, calls)
			}
		})
	}
}
