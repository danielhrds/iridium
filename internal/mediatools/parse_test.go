package mediatools

import (
	"reflect"
	"testing"
)

const codecFixture = "Codecs:\n D..... = Decoding supported\n -------\n DEV.LS h264 H.264 / AVC\n DEA.L. aac AAC audio\n"
const encoderFixture = "Encoders:\n V..... = Video\n ------\n V....D libx264 H.264 encoder\n A..... aac AAC encoder\n"
const decoderFixture = "Decoders:\n V..... = Video\n ------\n V....D h264 H.264 decoder\n A....D aac AAC decoder\n"
const demuxerFixture = "Formats:\n D.. = Demuxing supported\n ---\n D   mov,mp4,m4a,3gp,3g2,mj2 QuickTime / MOV\n D d dshow DirectShow device\n"
const muxerFixture = "Formats:\n .E. = Muxing supported\n ---\n  E  mp4 MP4 (MPEG-4 Part 14)\n  E  matroska Matroska\n"

func TestParseVersion(t *testing.T) {
	for _, test := range []struct {
		name, tool, output, version, configuration string
		wantError                                  bool
	}{
		{"snapshot", "ffmpeg", "ffmpeg version N-123-gabc Copyright\nbuilt with clang\nconfiguration: --enable-gpl\n", "N-123-gabc", "--enable-gpl", false},
		{"release CRLF", "ffprobe", "ffprobe version 6.1-full_build Copyright\r\nconfiguration: --enable-static\r\n", "6.1-full_build", "--enable-static", false},
		{"default configuration", "ffmpeg", "ffmpeg version 7.1\nconfiguration: \n", "7.1", "", false},
		{"wrong tool", "ffmpeg", "ffprobe version 6.1\nconfiguration: x\n", "", "", true},
		{"empty", "ffmpeg", "", "", "", true},
		{"missing version", "ffmpeg", "ffmpeg version \nconfiguration: x\n", "", "", true},
		{"missing configuration", "ffmpeg", "ffmpeg version 7.1\n", "", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			version, configuration, err := parseVersion(test.output, test.tool)
			if (err != nil) != test.wantError {
				t.Fatalf("parseVersion error = %v, wantError %v", err, test.wantError)
			}
			if !test.wantError && (version != test.version || configuration != test.configuration) {
				t.Fatalf("got version %q configuration %q", version, configuration)
			}
		})
	}
}

func TestParseCapabilities(t *testing.T) {
	for _, test := range []struct {
		name, output, header string
		width                int
		want                 []Capability
	}{
		{"codecs", codecFixture, "Codecs:", 6, []Capability{{"h264", "DEV.LS", "H.264 / AVC"}, {"aac", "DEA.L.", "AAC audio"}}},
		{"encoders", encoderFixture, "Encoders:", 6, []Capability{{"libx264", "V....D", "H.264 encoder"}, {"aac", "A.....", "AAC encoder"}}},
		{"decoders", decoderFixture, "Decoders:", 6, []Capability{{"h264", "V....D", "H.264 decoder"}, {"aac", "A....D", "AAC decoder"}}},
		{"device flag and aliases", demuxerFixture, "Formats:", 0, []Capability{{"mov,mp4,m4a,3gp,3g2,mj2", "D  ", "QuickTime / MOV"}, {"dshow", "D d", "DirectShow device"}}},
		{"muxers", muxerFixture, "Formats:", 0, []Capability{{"mp4", " E ", "MP4 (MPEG-4 Part 14)"}, {"matroska", " E ", "Matroska"}}},
		{"legacy format flags CRLF", "Formats:\r\n --\r\n D  mov,mp4 QuickTime\r\n", "Formats:", 0, []Capability{{"mov,mp4", "D ", "QuickTime"}}},
		{"no compiled encoders", "Encoders:\n ------\n", "Encoders:", 6, []Capability{}},
		{"Unicode description", "Encoders:\n ------\n V..... test V\u00eddeo\n", "Encoders:", 6, []Capability{{"test", "V.....", "V\u00eddeo"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseCapabilities(test.output, test.header, test.width)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestRejectMalformedCapabilities(t *testing.T) {
	for _, test := range []struct {
		name, output, header string
		width                int
	}{
		{"wrong header", "Codecs:\n -------\n", "Encoders:", 6},
		{"empty", "", "Codecs:", 6},
		{"no separator", "Codecs:\n D..... = Decoding\n", "Codecs:", 6},
		{"no indentation", "Codecs:\n -------\nDEV.LS h264 desc\n", "Codecs:", 6},
		{"short row", "Codecs:\n -------\n D\n", "Codecs:", 6},
		{"invalid flags", "Codecs:\n -------\n D!V.LS h264 desc\n", "Codecs:", 6},
		{"no media type", "Codecs:\n -------\n ...... test desc\n", "Codecs:", 6},
		{"decoding flag is not a media type", "Codecs:\n -------\n DE.... test desc\n", "Codecs:", 6},
		{"encoder requires a media type", "Encoders:\n ------\n .....D test desc\n", "Encoders:", 6},
		{"no name", "Codecs:\n -------\n DEV.LS \n", "Codecs:", 6},
		{"invalid name", "Codecs:\n -------\n DEV.LS = test\n", "Codecs:", 6},
		{"unknown format width", "Formats:\n ----\n D    mp4 desc\n", "Formats:", 0},
		{"no format direction", "Formats:\n ---\n     mp4 desc\n", "Formats:", 0},
		{"direction in wrong column", "Formats:\n ---\n   D mp4 desc\n", "Formats:", 0},
		{"invalid device flag", "Formats:\n ---\n D X mp4 desc\n", "Formats:", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseCapabilities(test.output, test.header, test.width); err == nil {
				t.Fatal("accepted a malformed table")
			}
		})
	}
}
