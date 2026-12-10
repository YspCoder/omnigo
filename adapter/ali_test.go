package adapter

import (
	"reflect"
	"testing"

	"github.com/YspCoder/omnigo/dto"
)

func TestAliNativeVideoMedia(t *testing.T) {
	raw := []map[string]interface{}{
		{"type": "first_clip", "url": "https://example.com/clip.mp4", "custom": "retained"},
		{"type": "last_frame", "url": "https://example.com/last.png"},
	}
	r := &dto.MediaRequest{Model: "wan2.7-i2v", Extra: map[string]interface{}{"media": raw}}
	_, payload, err := (&AliAdaptor{}).buildVideoRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := payload["input"].(map[string]interface{})["media"]; !reflect.DeepEqual(got, raw) {
		t.Fatalf("media=%v", got)
	}
	r.Extra = map[string]interface{}{"image": "https://example.com/first.png", "driving_audio": "https://example.com/audio.mp3"}
	_, payload, err = (&AliAdaptor{}).buildVideoRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	media := payload["input"].(map[string]interface{})["media"].([]map[string]interface{})
	if len(media) != 2 || media[1]["type"] != "driving_audio" {
		t.Fatalf("media=%v", media)
	}
	r.Model = "wan2.6-i2v"
	if _, _, err := (&AliAdaptor{}).buildVideoRequest(r); err == nil {
		t.Fatal("legacy model accepted native media")
	}
	r.Extra = map[string]interface{}{"image": "https://example.com/first.png", "audio_url": "https://example.com/audio.mp3"}
	_, payload, err = (&AliAdaptor{}).buildVideoRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	input := payload["input"].(map[string]interface{})
	if input["img_url"] == nil || input["audio_url"] == nil || input["media"] != nil {
		t.Fatalf("legacy input=%v", input)
	}
}

func TestAliHappyWanVideoRequest(t *testing.T) {
	r := &dto.MediaRequest{
		Type:       dto.MediaTypeVideo,
		Model:      "happywan",
		Prompt:     "make a cinematic transition",
		Resolution: "720P",
		Size:       "16:9",
		Duration:   8,
		Extra: map[string]interface{}{
			"image":               "https://example.com/first.png",
			"images":              []string{"https://example.com/last.png"},
			"video":               "https://example.com/reference.mp4",
			"reference_audio_url": "https://example.com/reference.mp3",
			"reference_task_type": "reference",
		},
	}

	endpoint, payload, err := (&AliAdaptor{}).buildVideoRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if endpoint != aliVideoEndpoint {
		t.Fatalf("endpoint = %q, want %q", endpoint, aliVideoEndpoint)
	}
	input := payload["input"].(map[string]interface{})
	media := input["media"].([]map[string]interface{})
	if len(media) != 4 || media[0]["type"] != "reference_image" || media[1]["type"] != "reference_image" || media[2]["type"] != "reference_video" || media[3]["type"] != "reference_audio" {
		t.Fatalf("media = %#v", media)
	}
	parameters := payload["parameters"].(map[string]interface{})
	if parameters["reference_task_type"] != "reference" || parameters["resolution"] != "720P" || parameters["ratio"] != "16:9" || parameters["duration"] != 8 {
		t.Fatalf("parameters = %#v", parameters)
	}
}
