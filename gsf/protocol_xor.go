package gsf

// ============================================================
// XOR 轻量加密
// 对 body 做 XOR 混淆，header 保持明文（用于路由）
// 性能开销极小（< 1ns/byte），提高逆向门槛
//
// 使用方式:
//   server: WithXORKey([]byte("my-secret-key"))
//   client: gsf.Dial(addr, gsf.WithClientXORKey([]byte("my-secret-key")))
//
// 注意: XOR 不是真正的加密，只是混淆。防的是抓包直接看明文，不防专业破解。
// ============================================================

// XORCipher XOR 加密器
type XORCipher struct {
	key []byte
}

// NewXORCipher 创建 XOR 加密器
func NewXORCipher(key []byte) *XORCipher {
	if len(key) == 0 {
		return nil
	}
	return &XORCipher{key: key}
}

// Apply 对 data 原地 XOR（加密和解密是同一个操作）
func (x *XORCipher) Apply(data []byte) {
	if x == nil || len(x.key) == 0 {
		return
	}
	keyLen := len(x.key)
	for i := range data {
		data[i] ^= x.key[i%keyLen]
	}
}
