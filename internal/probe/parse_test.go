package probe

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCodecHeaderHash(t *testing.T) {
	metadata, err := parse([]byte(`{"format":{"format_name":"mov"},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","extradata_hash":"SHA256:headers"}]}`))
	if err != nil || len(metadata.Streams) != 1 || metadata.Streams[0].ExtradataHash != "SHA256:headers" {
		t.Fatalf("codec header hash was lost: %+v %v", metadata, err)
	}
}

const metadataFixture = `{
 "format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"58.630000","start_time":"-0.021333","size":"123456789","bit_rate":"16845170"},
 "streams":[
  {"index":0,"codec_type":"video","codec_name":"av1","width":1920,"height":1082,"time_base":"1/60000","start_pts":-1280,"duration_ts":3517800,"duration":"58.630000","r_frame_rate":"60000/1001","avg_frame_rate":"120000/2002","sample_aspect_ratio":"4:3","disposition":{"default":1},"tags":{"rotate":"180"},"side_data_list":[{"side_data_type":"Display Matrix","rotation":90,"displaymatrix":"matrix values"}]},
  {"index":2,"codec_type":"audio","codec_name":"aac","time_base":"1/48000","sample_rate":"48000","channels":2,"channel_layout":"stereo","initial_padding":1024,"bit_rate":"160000","tags":{"title":"Game","language":"por"}},
  {"index":5,"codec_type":"audio","codec_name":"opus","sample_rate":"48000","channels":1,"tags":{"title":"Microphone"}},
  {"index":6,"codec_type":"subtitle","codec_name":"subrip"}
 ]
}`

func TestParseMetadata(t *testing.T) {
	got, err := parse([]byte(metadataFixture))
	if err != nil {
		t.Fatal(err)
	}
	if got.Duration == nil || *got.Duration != 58630*time.Millisecond || got.StartTime == nil || *got.StartTime != -21333*time.Microsecond || got.Size == nil || *got.Size != 123456789 || len(got.Streams) != 4 {
		t.Fatalf("incorrect container metadata: %#v", got)
	}
	video := got.Streams[0]
	if video.Video.Width != 1920 || video.Video.Height != 1082 || video.Codec != "av1" || !video.Default || *video.StartPTS != -1280 || *video.DurationTS != 3517800 || *video.TimeBase != (Rational{Numerator: 1, Denominator: 60000}) {
		t.Fatalf("incorrect video metadata: %#v", video)
	}
	if *video.Video.NominalFrameRate != (Rational{Numerator: 60000, Denominator: 1001}) || !reflect.DeepEqual(video.Video.NominalFrameRate, video.Video.AverageFrameRate) || *video.Video.SampleAspectRatio != (Rational{Numerator: 4, Denominator: 3}) {
		t.Fatalf("fractions changed: %#v", video.Video)
	}
	if *video.Video.RotationCCW != 90 || video.Video.DisplayMatrix != "matrix values" {
		t.Fatalf("display matrix did not take precedence over legacy tag: %#v", video.Video)
	}
	game, microphone := got.Streams[1], got.Streams[2]
	if game.InitialPadding != 1024 || microphone.InitialPadding != 0 {
		t.Fatal("audio codec delay was lost or applied to another stream")
	}
	if game.Index != 2 || microphone.Index != 5 || game.Title != "Game" || microphone.Title != "Microphone" || game.Language != "por" || *game.Audio.SampleRate != 48000 || game.Audio.Channels != 2 || microphone.Audio.Channels != 1 || game.Video != nil {
		t.Fatalf("audio streams were mixed or reindexed: %#v, %#v", game, microphone)
	}
	if got.Streams[3].Type != "subtitle" || got.Streams[3].Audio != nil || got.Streams[3].Video != nil {
		t.Fatal("non-audio/video stream was lost or misclassified")
	}
}

func TestParseUnknownMetadata(t *testing.T) {
	got, err := parse([]byte(`{"format":{"format_name":"matroska,webm","duration":"N/A"},"streams":[{"index":0,"codec_type":"video","r_frame_rate":"0/0","avg_frame_rate":"0/1","time_base":"0/0","sample_aspect_ratio":"0:1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	video := got.Streams[0].Video
	if got.Duration != nil || got.Size != nil || video.RotationCCW != nil || video.NominalFrameRate != nil || video.AverageFrameRate != nil || video.SampleAspectRatio != nil || got.Streams[0].TimeBase != nil {
		t.Fatal("unknown metadata was converted to a known value")
	}
}

func TestParseVideoColor(t *testing.T) {
	metadata, err := parse([]byte(`{"format":{"format_name":"mov"},"streams":[{"index":0,"codec_type":"video","pix_fmt":"yuv420p","color_range":"tv","color_space":"bt709","color_transfer":"bt709","color_primaries":"bt709"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	video := metadata.Streams[0].Video
	if video.PixelFormat != "yuv420p" || video.ColorRange != "tv" || video.ColorSpace != "bt709" || video.ColorTransfer != "bt709" || video.ColorPrimaries != "bt709" {
		t.Fatalf("video color information was lost: %+v", video)
	}
}

func TestParseMalformedMetadata(t *testing.T) {
	for _, data := range []string{
		`{`, `null`, `{}`, metadataFixture + `{}`,
		strings.Replace(metadataFixture, `"index":0`, `"index":-1`, 1),
		strings.Replace(metadataFixture, `"index":0`, `"unrelated":0`, 1),
		strings.Replace(metadataFixture, `"index":2`, `"index":0`, 1),
		strings.Replace(metadataFixture, `"width":1920`, `"width":-1`, 1),
		strings.Replace(metadataFixture, `"duration_ts":3517800`, `"duration_ts":-1`, 1),
		strings.Replace(metadataFixture, `"initial_padding":1024`, `"initial_padding":-1`, 1),
		strings.Replace(metadataFixture, `"60000/1001"`, `"60/0"`, 1),
		strings.Replace(metadataFixture, `"60000/1001"`, `"-60/1"`, 1),
		strings.Replace(metadataFixture, `"58.630000"`, `"-1"`, 1),
		strings.Replace(metadataFixture, `"58.630000"`, `"1000000000000"`, 1),
		strings.Replace(metadataFixture, `"58.630000"`, `"1m"`, 1),
		strings.Replace(metadataFixture, `"123456789"`, `"9223372036854775808"`, 1),
		strings.Replace(metadataFixture, `"sample_rate":"48000"`, `"sample_rate":"invalid"`, 1),
	} {
		t.Run(data[:min(60, len(data))], func(t *testing.T) {
			if _, err := parse([]byte(data)); err == nil {
				t.Fatal("accepted malformed metadata")
			}
		})
	}
}

func TestParseLegacyRotation(t *testing.T) {
	for _, test := range []struct {
		value string
		want  float64
	}{
		{"90", -90}, {"-90", 90}, {"450", -90},
	} {
		got, err := parse([]byte(`{"format":{"format_name":"mp4"},"streams":[{"index":0,"codec_type":"video","tags":{"rotate":"` + test.value + `"}}]}`))
		if err != nil || got.Streams[0].Video.RotationCCW == nil || *got.Streams[0].Video.RotationCCW != test.want {
			t.Fatalf("rotation %s: %#v, %v", test.value, got, err)
		}
	}
	if _, err := parse([]byte(`{"format":{"format_name":"mp4"},"streams":[{"index":0,"codec_type":"video","tags":{"rotate":"NaN"}}]}`)); err == nil {
		t.Fatal("accepted non-finite rotation")
	}
}
