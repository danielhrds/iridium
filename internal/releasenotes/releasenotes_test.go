package releasenotes

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	notes := "## Viewer mode\r\n\r\n- **Volume slider.** Viewer mode now has\r\n  a slider.\r\n* Second `item` with [a link](https://example.com/x).\r\n\r\nPlain text\r\ncontinues here.\r\n### \r\n# Fixes\r\nUnclosed **bold and [bracket"
	want := []Block{
		{Heading, []Span{{"Viewer mode", false}}},
		{Bullet, []Span{{"Volume slider.", true}, {" Viewer mode now has a slider.", false}}},
		{Bullet, []Span{{"Second item with a link.", false}}},
		{Paragraph, []Span{{"Plain text continues here.", false}}},
		{Heading, []Span{{"Fixes", false}}},
		{Paragraph, []Span{{"Unclosed ", false}, {"bold and [bracket", true}}},
	}
	if got := Parse(notes); !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse:\n got %+v\nwant %+v", got, want)
	}
	if got := Parse(" \n\n"); len(got) != 0 {
		t.Fatalf("blank notes: %+v", got)
	}
}
