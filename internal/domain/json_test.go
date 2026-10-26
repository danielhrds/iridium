package domain

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestModelJSONRoundTrip(t *testing.T) {
	request := exampleExport()
	request.Settings.Mode = Reencode
	request.Settings.MaxBytes = new(int64(50_000_000))
	request.Settings.FrameRate = &Rational{60, 1}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}

	got, err := DecodeExportRequest(data)
	if err != nil || !reflect.DeepEqual(got, request) {
		t.Fatalf("export JSON changed values or references: %#v, %v", got, err)
	}

	project := request.Project
	project.Assets[0].Duration = new(seconds(math.MaxInt64))
	project.Clips[0].Range = TimeRange{seconds(math.MaxInt64 - 2), seconds(math.MaxInt64 - 1)}
	data, err = json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}

	decoded, err := DecodeProject(data)
	if err != nil || !reflect.DeepEqual(decoded, project) {
		t.Fatalf("project JSON rounded int64 timestamps: %#v, %v", decoded, err)
	}
}

func TestInvalidModelJSON(t *testing.T) {
	data, err := json.Marshal(exampleExport())
	if err != nil {
		t.Fatal(err)
	}

	for _, invalid := range [][]byte{
		nil, []byte("null"), []byte("[]"), []byte("{"),
		append(append([]byte{}, data...), []byte(" {}")...),
		[]byte(strings.Replace(string(data), `"video_stream":0`, `"video_stream":9223372036854775808`, 1)),
		[]byte(strings.Replace(string(data), `"ticks":40`, `"ticks":40.5`, 1)),
		[]byte(strings.Replace(string(data), `"audio_streams":[5,2]`, `"audio_streams":[0]`, 1)),
		[]byte(strings.Replace(string(data), `"stream_copy"`, `"invalid"`, 1)),
		[]byte(strings.Replace(string(data), `"container":"mp4"`, `"container":"mp4","unexpected":true`, 1)),
		[]byte(strings.Repeat(" ", modelJSONLimit+1)),
	} {
		if _, err := DecodeExportRequest(invalid); err == nil {
			t.Fatalf("accepted invalid export JSON: %.100s", invalid)
		}
	}

	if _, err := DecodeProject([]byte(`{"assets":[],"clips":[],"unexpected":1}`)); err == nil {
		t.Fatal("accepted an unknown project field")
	}

	if _, err := DecodeProject([]byte(`{"assets":[],"clips":[{"id":"orphan","asset_id":"missing"}]}`)); err == nil {
		t.Fatal("accepted a broken clip reference")
	}
}
