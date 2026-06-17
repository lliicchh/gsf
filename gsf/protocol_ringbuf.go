package gsf

import (
	"errors"
	"io"
)

// errBufferFull 表示缓冲区已满且无法压缩出空间(正常情况下不会发生:
// buffer 容量 = MaxMsgSize + header*2,单条消息超过 MaxMsgSize 会在 readLoop 提前断连)。
// 作为护栏存在,把潜在的 0 字节读空转变成一次干净的断连。
var errBufferFull = errors.New("gsf: read buffer full")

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

// fill 从 reader 读一次数据填充缓冲区,返回读到的字节数。
// 命名不用 ReadFrom 是有意的:它只做单次 Read,不满足 io.ReaderFrom(读到 EOF)语义。
func (rb *ringBuffer) fill(r io.Reader) (int, error) {
	// 如果剩余尾部空间不足一半，先 shift 回收已读区
	if rb.size-rb.w < rb.size/2 {
		rb.Shift()
	}
	// 护栏:压缩后仍无空间,说明缓冲被未消费数据占满,直接报错断连,避免 0 字节读空转
	if rb.w >= rb.size {
		return 0, errBufferFull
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
