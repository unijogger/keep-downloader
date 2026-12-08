package fetch

import "encoding/binary"

// isaac64 是 Bob Jenkins 的 ISAAC64 伪随机数生成器 (公有领域算法) 的 Go 实现,
// 用来生成视频号加密视频的密钥流。
type isaac64 struct {
	randrsl [256]uint64
	mm      [256]uint64
	aa      uint64
	bb      uint64
	cc      uint64
	randcnt int
}

func newIsaac64(seed uint64) *isaac64 {
	r := &isaac64{}
	r.randrsl[0] = seed
	r.init()
	return r
}

func (r *isaac64) generate() {
	a := r.aa
	r.cc++
	b := r.bb + r.cc
	mm := &r.mm
	ind := func(x uint64) uint64 { return mm[(x>>3)&255] }
	step := func(mix uint64, i, j int) {
		x := mm[i]
		a = mix + mm[j]
		y := ind(x) + a + b
		mm[i] = y
		b = ind(y>>8) + x
		r.randrsl[i] = b
	}
	for i := 0; i < 256; i += 4 {
		j := (i + 128) & 255
		step(^(a ^ (a << 21)), i, j)
		step(a^(a>>5), i+1, j+1)
		step(a^(a<<12), i+2, j+2)
		step(a^(a>>33), i+3, j+3)
	}
	r.aa = a
	r.bb = b
	r.randcnt = 256
}

func (r *isaac64) init() {
	const golden = 0x9e3779b97f4a7c13
	a, b, c, d, e, f, g, h := uint64(golden), uint64(golden), uint64(golden), uint64(golden),
		uint64(golden), uint64(golden), uint64(golden), uint64(golden)
	mix := func() {
		a -= e
		f ^= h >> 9
		h += a
		b -= f
		g ^= a << 9
		a += b
		c -= g
		h ^= b >> 23
		b += c
		d -= h
		a ^= c << 15
		c += d
		e -= a
		b ^= d >> 14
		d += e
		f -= b
		c ^= e << 20
		e += f
		g -= c
		d ^= f >> 17
		f += g
		h -= d
		e ^= g << 14
		g += h
	}
	for i := 0; i < 4; i++ {
		mix()
	}
	pass := func(src *[256]uint64) {
		for i := 0; i < 256; i += 8 {
			a += src[i]
			b += src[i+1]
			c += src[i+2]
			d += src[i+3]
			e += src[i+4]
			f += src[i+5]
			g += src[i+6]
			h += src[i+7]
			mix()
			r.mm[i], r.mm[i+1], r.mm[i+2], r.mm[i+3] = a, b, c, d
			r.mm[i+4], r.mm[i+5], r.mm[i+6], r.mm[i+7] = e, f, g, h
		}
	}
	pass(&r.randrsl)
	pass(&r.mm)
	r.generate()
}

func (r *isaac64) next() uint64 {
	if r.randcnt == 0 {
		r.generate()
	}
	r.randcnt--
	return r.randrsl[r.randcnt]
}

// wxKeystream 返回视频号解密用的密钥流: 以 seed 初始化 ISAAC64, 依次取 size/8 个数,
// 每个数按大端写成 8 字节。size 必须是 8 的倍数。
//
// 结果与 res-downloader 前端的 WASM 实现 (WxIsaac64.generate 后整段倒序) 逐字节相同,
// 由 TestWxKeystreamMatchesReference 核对。
func wxKeystream(seed uint64, size int) []byte {
	r := newIsaac64(seed)
	out := make([]byte, size)
	for i := 0; i < size; i += 8 {
		binary.BigEndian.PutUint64(out[i:], r.next())
	}
	return out
}
