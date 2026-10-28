package cut

import "encoding/binary"

// These are conservative access-point checks, not complete codec validators.
// Unknown packaging or reference structures stay inconclusive.
func independentPacket(codec string, width int, data []byte) bool {
	switch codec {
	case "h264":
		return width >= 1 && width <= 4 && nalAccess(data, width)
	case "av1":
		sequence, reduced := false, false
		for len(data) > 0 {
			header := data[0]
			data = data[1:]
			if header&0x81 != 0 || header&2 == 0 {
				return false
			}
			if header&4 != 0 {
				// Layered streams require operating-point/reference analysis.
				return false
			}
			size, n := binary.Uvarint(data)
			if n <= 0 || n > 8 || size > uint64(len(data)-n) {
				return false
			}
			payload := data[n : n+int(size)]
			data = data[n+int(size):]
			switch (header >> 3) & 15 {
			case 1:
				if len(payload) == 0 {
					return false
				}
				sequence, reduced = true, payload[0]&8 != 0
			case 3, 6:
				// AV1 uncompressed_header(): show_existing_frame, frame_type,
				// show_frame. A shown KEY_FRAME resets the reference slots.
				return sequence && len(payload) > 0 && (reduced || payload[0]&0xf0 == 0x10)
			}
		}
	}
	return false
}

func nalAccess(data []byte, width int) bool {
	seen := false
	for len(data) >= width {
		size := 0
		for _, b := range data[:width] {
			size = size<<8 | int(b)
		}
		data = data[width:]
		if size == 0 || size > len(data) || data[0]&0x80 != 0 {
			return false
		}
		kind := data[0] & 31
		if kind >= 1 && kind <= 5 {
			if kind != 5 {
				return false
			}
			seen = true
		}
		data = data[size:]
	}
	return seen && len(data) == 0
}
