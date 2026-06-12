package network

import (
	"io"
)

// ringBuffer 环形缓冲区
// 用于 readLoop 减少内存分配，复用读缓冲区
type ringBuffer struct {
	buf  []byte
	size int
	r    int // 读指针
	w    int // 写指针
}

func newRingBuffer(size int) *ringBuffer {
	return &ringBuffer{
		buf:  make([]byte, size),
		size: size,
	}
}

// Len 返回可读字节数
func (rb *ringBuffer) Len() int {
	return rb.w - rb.r
}

// Reset 重置读写指针
func (rb *ringBuffer) Reset() {
	rb.r = 0
	rb.w = 0
}

// Shift 压缩缓冲区，把已读部分回收
func (rb *ringBuffer) Shift() {
	if rb.r == 0 {
		return
	}
	n := copy(rb.buf, rb.buf[rb.r:rb.w])
	rb.r = 0
	rb.w = n
}

// ReadFrom 从 reader 读数据填充缓冲区
func (rb *ringBuffer) ReadFrom(r io.Reader) (int, error) {
	// 如果剩余空间不足一半，先 shift
	if rb.size-rb.w < rb.size/2 {
		rb.Shift()
	}

	n, err := r.Read(rb.buf[rb.w:])
	rb.w += n
	return n, err
}

// Peek 查看 n 字节但不消费（不够则返回 nil）
func (rb *ringBuffer) Peek(n int) []byte {
	if rb.Len() < n {
		return nil
	}
	return rb.buf[rb.r : rb.r+n]
}

// Discard 丢弃 n 字节
func (rb *ringBuffer) Discard(n int) {
	rb.r += n
}

// Read 读取 n 字节并消费
func (rb *ringBuffer) Read(n int) []byte {
	if rb.Len() < n {
		return nil
	}
	data := rb.buf[rb.r : rb.r+n]
	rb.r += n
	return data
}
