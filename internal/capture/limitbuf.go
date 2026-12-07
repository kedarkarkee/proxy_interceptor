package capture

// LimitBuffer accumulates up to Limit bytes while counting everything written.
// It never returns an error, so it is safe to use with io.TeeReader.
type LimitBuffer struct {
	Limit int64
	buf   []byte
	size  int64
}

// Write implements io.Writer.
func (b *LimitBuffer) Write(p []byte) (int, error) {
	b.size += int64(len(p))
	if room := b.Limit - int64(len(b.buf)); room > 0 {
		if int64(len(p)) > room {
			b.buf = append(b.buf, p[:room]...)
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

// Body returns the captured body.
func (b *LimitBuffer) Body() Body {
	return Body{Data: b.buf, Size: b.size, Truncated: b.size > int64(len(b.buf))}
}

// Size returns the total bytes written so far.
func (b *LimitBuffer) Size() int64 { return b.size }
