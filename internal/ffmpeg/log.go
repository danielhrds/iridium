package ffmpeg

const logLimit = 64 << 10

type logTail struct {
	data      []byte
	start     int
	size      int
	truncated bool
}

func newLogTail() *logTail {
	return &logTail{data: make([]byte, logLimit)}
}

func (log *logTail) Write(data []byte) (int, error) {
	length := len(data)
	if length >= len(log.data) {
		log.truncated = log.truncated || log.size != 0 || length > len(log.data)
		copy(log.data, data[length-len(log.data):])
		log.start, log.size = 0, len(log.data)
		return length, nil
	}
	end := (log.start + log.size) % len(log.data)
	first := min(length, len(log.data)-end)
	copy(log.data[end:], data[:first])
	copy(log.data, data[first:])
	if overflow := log.size + length - len(log.data); overflow > 0 {
		log.start = (log.start + overflow) % len(log.data)
		log.truncated = true
	}
	log.size = min(log.size+length, len(log.data))
	return length, nil
}

func (log *logTail) text() string {
	data := make([]byte, log.size)
	first := min(log.size, len(log.data)-log.start)
	copy(data, log.data[log.start:log.start+first])
	copy(data[first:], log.data[:log.size-first])
	return string(data)
}
