package tracing

import "testing"

const sdpAV = "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\nm=video 4002 RTP/AVP 102\r\nb=AS:384\r\na=rtpmap:102 H264/90000\r\n"

func TestSDPHasVideo(t *testing.T) {
	refused := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 8\r\nm=video 0 RTP/AVP 102\r\n"
	audio := "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 8\r\n"
	for body, want := range map[string]bool{sdpAV: true, refused: false, audio: false, "": false, "not sdp": false} {
		if got := sdpHasVideo([]byte(body)); got != want {
			t.Errorf("%q: %v, want %v", body, got, want)
		}
	}
}

func TestDialogVideoNeedsOfferAndAnswer(t *testing.T) {
	var d dialogRow
	d.apply(&msgRow{Proto: "sip", IsRequest: true, sdpVideo: true})
	if d.VideoMask != videoOffered {
		t.Fatalf("mask %d after the offer", d.VideoMask)
	}
	d.apply(&msgRow{Proto: "sip", IsRequest: false, sdpVideo: false})
	if d.VideoMask != videoOffered {
		t.Fatalf("a refused video stream set the mask: %d", d.VideoMask)
	}
	d.apply(&msgRow{Proto: "sip", IsRequest: false, sdpVideo: true})
	if d.VideoMask != videoOffered|videoAnswered {
		t.Fatalf("mask %d after the answer", d.VideoMask)
	}
}
