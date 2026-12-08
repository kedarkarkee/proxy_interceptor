package proxy

import (
	"encoding/binary"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
)

const (
	maxWSMessages   = 5000    // per connection; oldest dropped beyond this
	maxWSMessageLen = 1 << 20 // bytes kept per message
)

// wsRecorder wraps the upstream side of an upgraded connection.
// ReverseProxy reads server->client bytes via Read and writes client->server
// bytes via Write, so each direction gets its own frame parser.
type wsRecorder struct {
	rwc        io.ReadWriteCloser
	p          *Proxy
	x          *exchange
	fromServer *frameParser
	fromClient *frameParser
	up, down   atomic.Int64
	closeOnce  sync.Once
}

func newWSRecorder(p *Proxy, x *exchange, rwc io.ReadWriteCloser) *wsRecorder {
	w := &wsRecorder{rwc: rwc, p: p, x: x}
	limit := int(min(x.maxBody, maxWSMessageLen))
	w.fromServer = &frameParser{limit: limit, emit: func(m capture.WSMessage) { w.add(m) }}
	w.fromClient = &frameParser{limit: limit, client: true, emit: func(m capture.WSMessage) { w.add(m) }}
	return w
}

func (w *wsRecorder) add(m capture.WSMessage) {
	up, down := w.up.Load(), w.down.Load()
	w.p.store.Update(w.x.id, func(e *capture.Entry) {
		e.WSMessages = append(e.WSMessages, m)
		if len(e.WSMessages) > maxWSMessages {
			e.WSMessages = append(e.WSMessages[:0:0], e.WSMessages[len(e.WSMessages)-maxWSMessages:]...)
		}
		e.BytesUp, e.BytesDown = up, down
	})
}

func (w *wsRecorder) Read(b []byte) (int, error) {
	n, err := w.rwc.Read(b)
	if n > 0 {
		w.down.Add(int64(n))
		w.fromServer.feed(b[:n])
	}
	return n, err
}

func (w *wsRecorder) Write(b []byte) (int, error) {
	n, err := w.rwc.Write(b)
	if n > 0 {
		w.up.Add(int64(n))
		w.fromClient.feed(b[:n])
	}
	return n, err
}

func (w *wsRecorder) Close() error {
	err := w.rwc.Close()
	w.closeOnce.Do(func() {
		w.x.finishOnce.Do(func() {
			end := time.Now()
			t := w.x.timings(end)
			w.p.store.Update(w.x.id, func(e *capture.Entry) {
				e.EndedAt = end
				e.Timings = t
				e.State = capture.StateComplete
				e.BytesUp, e.BytesDown = w.up.Load(), w.down.Load()
			})
		})
	})
	return err
}

// frameParser incrementally decodes RFC 6455 frames from one direction of a
// stream, reassembling fragmented messages.
type frameParser struct {
	limit  int
	client bool // client frames are masked
	emit   func(capture.WSMessage)

	mu        sync.Mutex
	hdr       []byte
	inPayload bool
	remaining uint64
	fin       bool
	opcode    byte
	masked    bool
	mask      [4]byte
	maskPos   int
	frame     []byte // current frame payload (capped)
	frameSize int64

	msgOpcode byte
	msgData   []byte
	msgSize   int64
	inMsg     bool
}

func (f *frameParser) feed(p []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(p) > 0 {
		if !f.inPayload {
			f.hdr = append(f.hdr, p[0])
			p = p[1:]
			need := f.headerLen()
			if need < 0 || len(f.hdr) < need {
				continue
			}
			f.parseHeader()
			if f.remaining == 0 {
				f.finishFrame()
			}
			continue
		}
		take := uint64(len(p))
		if take > f.remaining {
			take = f.remaining
		}
		chunk := p[:take]
		p = p[take:]
		f.remaining -= take
		f.frameSize += int64(len(chunk))
		if room := f.limit - len(f.frame); room > 0 {
			keep := chunk
			if len(keep) > room {
				keep = keep[:room]
			}
			start := len(f.frame)
			f.frame = append(f.frame, keep...)
			if f.masked {
				for i := start; i < len(f.frame); i++ {
					f.frame[i] ^= f.mask[(f.maskPos+i-start)%4]
				}
			}
		}
		f.maskPos = (f.maskPos + len(chunk)) % 4
		if f.remaining == 0 {
			f.finishFrame()
		}
	}
}

// headerLen returns the full header length once enough bytes are known, or -1.
func (f *frameParser) headerLen() int {
	if len(f.hdr) < 2 {
		return -1
	}
	n := 2
	switch f.hdr[1] & 0x7f {
	case 126:
		n += 2
	case 127:
		n += 8
	}
	if f.hdr[1]&0x80 != 0 {
		n += 4
	}
	return n
}

func (f *frameParser) parseHeader() {
	h := f.hdr
	f.fin = h[0]&0x80 != 0
	f.opcode = h[0] & 0x0f
	f.masked = h[1]&0x80 != 0
	i := 2
	switch l := h[1] & 0x7f; l {
	case 126:
		f.remaining = uint64(binary.BigEndian.Uint16(h[2:4]))
		i = 4
	case 127:
		f.remaining = binary.BigEndian.Uint64(h[2:10])
		i = 10
	default:
		f.remaining = uint64(l)
	}
	if f.masked {
		copy(f.mask[:], h[i:i+4])
	}
	f.maskPos = 0
	f.frame = f.frame[:0]
	f.frameSize = 0
	f.inPayload = true
	f.hdr = f.hdr[:0]
}

func (f *frameParser) finishFrame() {
	f.inPayload = false
	data := append([]byte(nil), f.frame...)
	if f.opcode >= 8 { // control frame, may interleave a fragmented message
		f.emit(capture.WSMessage{
			Time: time.Now(), FromClient: f.client, Opcode: int(f.opcode),
			Data: data, Size: f.frameSize, Truncated: f.frameSize > int64(len(data)),
		})
		return
	}
	if f.opcode != 0 || !f.inMsg {
		f.msgOpcode = f.opcode
		f.msgData = nil
		f.msgSize = 0
		f.inMsg = true
	}
	if room := f.limit - len(f.msgData); room > 0 {
		if len(data) > room {
			data = data[:room]
		}
		f.msgData = append(f.msgData, data...)
	}
	f.msgSize += f.frameSize
	if f.fin {
		f.emit(capture.WSMessage{
			Time: time.Now(), FromClient: f.client, Opcode: int(f.msgOpcode),
			Data: f.msgData, Size: f.msgSize, Truncated: f.msgSize > int64(len(f.msgData)),
		})
		f.inMsg = false
		f.msgData = nil
	}
}
