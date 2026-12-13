package sabr

import (
	"encoding/binary"
	"math"
	"strings"
)

const (
	boxHeader        = 8
	nalLength        = 4
	nalSEI           = 6
	seiRecoveryPoint = 6
	seiReserved      = 254
)

// markerHider makes H.264 recovery points unreadable while a segment arrives. YouTube's 60 fps H.264 carries one on
// a plain frame in the middle of a segment, which the container rightly does not list as a key frame. Chrome 159
// takes it for one, starts there when a viewer resumes or seeks past it, and fails to decode the next frame.
type markerHider struct {
	at  int // the next box or NAL header
	end int // the end of the media box being read
}

// hide walks the headers that are whole in data. A header cut by the end of data waits for the next call, so the
// byte it changes always belongs to the part that just arrived and nobody has read it yet.
func (h *markerHider) hide(data []byte) {
	for {
		if h.at >= h.end {
			if h.at > len(data)-boxHeader {
				return
			}
			size := int(binary.BigEndian.Uint32(data[h.at:]))
			if size < boxHeader {
				h.at = math.MaxInt
				return
			}
			if string(data[h.at+4:h.at+8]) != "mdat" {
				h.at += size
				continue
			}
			h.end = h.at + size
			h.at += boxHeader
			continue
		}
		if h.at > len(data)-nalLength-2 {
			return
		}
		nal := data[h.at+nalLength:]
		if nal[0]&0x1f == nalSEI && nal[1] == seiRecoveryPoint {
			nal[1] = seiReserved
		}
		h.at += nalLength + int(binary.BigEndian.Uint32(data[h.at:]))
	}
}

func (f *Format) isH264() bool { return strings.Contains(f.MimeType, "avc1") }
