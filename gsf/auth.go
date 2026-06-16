package gsf

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// ============================================================
// 认证模块
//
// 流程:
//   1. 客户端完成 TCP 握手（协议版本协商）
//   2. 客户端发送 MsgTypeAuth 消息，携带 token
//   3. 服务端验证 token，绑定 UID 到 session
//   4. 后续业务消息经过 AuthMiddleware 检查认证状态
//
// 消息类型: MsgTypeAuth = 5 (框架保留)
// ============================================================

const (
	MsgTypeAuth     uint16 = 5 // 认证请求
	MsgTypeAuthResp uint16 = 6 // 认证响应

	// Session data keys
	AuthUIDKey       = "auth_uid"      // 认证后的用户 ID
	AuthTimeKey      = "auth_time"     // 认证时间
	AuthenticatedKey = "authenticated" // 是否已认证
	AuthDeviceKey    = "auth_device"   // 设备标识
)

// AuthReq 认证请求
type AuthReq struct {
	Token    string `json:"token"`
	DeviceID string `json:"device_id"` // 客户端设备标识（用于踢重复登录）
}

// AuthResp 认证响应
type AuthResp struct {
	Ok       bool   `json:"ok"`
	UID      string `json:"uid,omitempty"`
	Reason   string `json:"reason,omitempty"`
	ServerTS int64  `json:"server_ts"` // 服务器时间戳（客户端可用于时间同步）
}

// TokenValidator token 验证接口
// 业务层实现此接口提供具体的 token 校验逻辑
type TokenValidator interface {
	// Validate 验证 token，返回用户 ID
	// 如果验证失败返回 error
	Validate(token string) (uid string, err error)
}

// TokenValidatorFunc 函数适配器
type TokenValidatorFunc func(token string) (uid string, err error)

func (f TokenValidatorFunc) Validate(token string) (string, error) {
	return f(token)
}

// ============================================================
// AuthMiddleware 认证中间件
// 未认证的 session 只能发送 MsgTypeAuth，其他消息一律拒绝
// ============================================================

func AuthMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			// 认证消息和重连消息不需要检查认证状态
			if msg.Type == MsgTypeAuth || msg.Type == MsgTypeReconnect {
				next(s, msg)
				return
			}

			// 检查是否已认证
			if !IsAuthenticated(s) {
				Logger.Warn("unauthenticated message rejected",
					slog.Uint64("session_id", s.ID()),
					slog.Any("msg_type", msg.Type),
				)
				SendError(s, ErrCodeUnauthorized, "please authenticate first")
				return
			}

			next(s, msg)
		}
	}
}

// IsAuthenticated 检查 session 是否已通过认证
func IsAuthenticated(s *Session) bool {
	v, ok := s.Get(AuthenticatedKey)
	if !ok {
		return false
	}
	authenticated, _ := v.(bool)
	return authenticated
}

// GetUID 获取已认证 session 的用户 ID
func GetUID(s *Session) string {
	v, ok := s.Get(AuthUIDKey)
	if !ok {
		return ""
	}
	uid, _ := v.(string)
	return uid
}

// ============================================================
// RegisterAuthHandler 注册认证消息处理
// 在 Router 上注册 MsgTypeAuth 的处理函数
// ============================================================

func RegisterAuthHandler(router *Router, validator TokenValidator, opts ...AuthOption) {
	authOpts := defaultAuthOpts()
	for _, o := range opts {
		o(authOpts)
	}

	router.Handle(MsgTypeAuth, func(s *Session, msg *Msg) {
		handleAuth(s, msg, validator, authOpts)
	})
}

func handleAuth(s *Session, msg *Msg, validator TokenValidator, opts *authOpts) {
	// 已经认证过，不允许重复认证
	if IsAuthenticated(s) {
		s.SendProto(MsgTypeAuthResp, &AuthResp{
			Ok:       true,
			UID:      GetUID(s),
			ServerTS: time.Now().UnixMilli(),
		})
		return
	}

	// 解析认证请求
	var req AuthReq
	if err := json.Unmarshal(msg.Data, &req); err != nil {
		s.SendProto(MsgTypeAuthResp, &AuthResp{
			Ok:     false,
			Reason: "invalid auth message format",
		})
		return
	}

	// 校验 token
	if req.Token == "" {
		s.SendProto(MsgTypeAuthResp, &AuthResp{
			Ok:     false,
			Reason: "token is required",
		})
		return
	}

	uid, err := validator.Validate(req.Token)
	if err != nil {
		Logger.Warn("auth failed",
			slog.Uint64("session_id", s.ID()),
			slog.String("remote", s.RemoteAddr()),
			slog.String("error", err.Error()),
		)
		s.SendProto(MsgTypeAuthResp, &AuthResp{
			Ok:     false,
			Reason: "authentication failed",
		})

		// 可选：认证失败超过次数断开连接
		if opts.maxAuthAttempts > 0 {
			attempts := incrAuthAttempts(s)
			if attempts >= opts.maxAuthAttempts {
				Logger.Warn("too many auth attempts, disconnecting",
					slog.Uint64("session_id", s.ID()),
				)
				SendError(s, ErrCodeUnauthorized, "too many failed attempts")
				s.Close()
			}
		}
		return
	}

	// 认证成功，绑定 UID
	s.Set(AuthenticatedKey, true)
	s.Set(AuthUIDKey, uid)
	s.Set(AuthTimeKey, time.Now())
	if req.DeviceID != "" {
		s.Set(AuthDeviceKey, req.DeviceID)
	}

	// 建立 UID → Session 索引（O(1) 查找）
	if s.srv != nil {
		s.srv.IndexSessionUID(uid, s)
	}

	// 踢重复登录回调
	if opts.onDuplicateLogin != nil {
		opts.onDuplicateLogin(uid, s)
	}

	Logger.Info("player authenticated",
		slog.Uint64("session_id", s.ID()),
		slog.String("uid", uid),
		slog.String("device", req.DeviceID),
	)

	// 认证成功回调（生成重连 token、标记在线等）
	if opts.onAuthSuccess != nil {
		opts.onAuthSuccess(uid, s)
	}

	s.SendProto(MsgTypeAuthResp, &AuthResp{
		Ok:       true,
		UID:      uid,
		ServerTS: time.Now().UnixMilli(),
	})
}

// ============================================================
// Auth 配置选项
// ============================================================

type authOpts struct {
	maxAuthAttempts  int
	authTimeout      time.Duration
	onDuplicateLogin func(uid string, newSession *Session)
	onAuthSuccess    func(uid string, session *Session) // 认证成功后回调
}

type AuthOption func(*authOpts)

func defaultAuthOpts() *authOpts {
	return &authOpts{
		maxAuthAttempts: 5,
		authTimeout:     10 * time.Second,
	}
}

// WithMaxAuthAttempts 设置最大认证尝试次数（超过则断开）
func WithMaxAuthAttempts(n int) AuthOption {
	return func(o *authOpts) {
		o.maxAuthAttempts = n
	}
}

// WithAuthTimeout 设置认证超时（连接后必须在此时间内完成认证）
func WithAuthTimeout(d time.Duration) AuthOption {
	return func(o *authOpts) {
		o.authTimeout = d
	}
}

// WithDuplicateLoginHandler 设置重复登录回调
// 当同一 UID 再次认证时调用，业务层可用来踢掉旧 session
func WithDuplicateLoginHandler(fn func(uid string, newSession *Session)) AuthOption {
	return func(o *authOpts) {
		o.onDuplicateLogin = fn
	}
}

// WithOnAuthSuccess 认证成功后的回调
// 用于生成重连 token、标记在线状态、加载玩家数据等
func WithOnAuthSuccess(fn func(uid string, session *Session)) AuthOption {
	return func(o *authOpts) {
		o.onAuthSuccess = fn
	}
}

func incrAuthAttempts(s *Session) int {
	key := "_auth_attempts"
	v, _ := s.Get(key)
	count, _ := v.(int)
	count++
	s.Set(key, count)
	return count
}

// ============================================================
// HMACTokenValidator 基于 HMAC-SHA256 的简单 token 校验
//
// Token 格式: base64(uid + "." + expireTS + "." + signature)
// 适用于自签发 token 场景（无需外部认证服务）
// ============================================================

type HMACTokenValidator struct {
	secret []byte
}

func NewHMACTokenValidator(secret []byte) *HMACTokenValidator {
	return &HMACTokenValidator{secret: secret}
}

func (v *HMACTokenValidator) Validate(token string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", errors.New("invalid token encoding")
	}

	parts := strings.SplitN(string(raw), ".", 3)
	if len(parts) != 3 {
		return "", errors.New("invalid token format")
	}

	uid := parts[0]
	expireStr := parts[1]
	sig := parts[2]

	// 验证签名
	payload := uid + "." + expireStr
	expectedSig := v.sign(payload)
	if sig != expectedSig {
		return "", errors.New("invalid token signature")
	}

	// 验证过期时间
	var expireTS int64
	if _, err := fmt.Sscanf(expireStr, "%d", &expireTS); err != nil {
		return "", errors.New("invalid expire timestamp")
	}
	if time.Now().UnixMilli() > expireTS {
		return "", errors.New("token expired")
	}

	return uid, nil
}

// GenerateToken 生成 token（给登录服务用）
func (v *HMACTokenValidator) GenerateToken(uid string, ttl time.Duration) string {
	expireTS := time.Now().Add(ttl).UnixMilli()
	payload := fmt.Sprintf("%s.%d", uid, expireTS)
	sig := v.sign(payload)
	raw := payload + "." + sig
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func (v *HMACTokenValidator) sign(payload string) string {
	h := hmac.New(sha256.New, v.secret)
	h.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// ============================================================
// AuthTimeoutWatcher 认证超时监控
// 连接建立后如果超时未认证，自动断开
// ============================================================

type AuthTimeoutWatcher struct {
	timeout time.Duration
	srv     *Server
	stopCh  chan struct{}
}

func NewAuthTimeoutWatcher(srv *Server, timeout time.Duration) *AuthTimeoutWatcher {
	return &AuthTimeoutWatcher{
		timeout: timeout,
		srv:     srv,
		stopCh:  make(chan struct{}),
	}
}

func (w *AuthTimeoutWatcher) Start() {
	go safeGo("authTimeoutWatcher", func() {
		ticker := time.NewTicker(w.timeout / 2)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				w.check()
			case <-w.stopCh:
				return
			}
		}
	})
}

func (w *AuthTimeoutWatcher) Stop() {
	close(w.stopCh)
}

func (w *AuthTimeoutWatcher) check() {
	now := time.Now()
	deadline := now.Add(-w.timeout)

	w.srv.mu.RLock()
	snapshot := make([]*Session, 0)
	for _, sess := range w.srv.sessions {
		if !IsAuthenticated(sess) {
			snapshot = append(snapshot, sess)
		}
	}
	w.srv.mu.RUnlock()

	for _, sess := range snapshot {
		// 检查连接创建时间（用 session ID 的生成顺序近似判断）
		// 更精确的做法是在 session 上记录 createTime
		if connTime, ok := sess.Get("_conn_time"); ok {
			if ct, ok := connTime.(time.Time); ok && ct.Before(deadline) {
				Logger.Warn("auth timeout, disconnecting",
					slog.Uint64("session_id", sess.ID()),
				)
				SendError(sess, ErrCodeUnauthorized, "authentication timeout")
				sess.Close()
			}
		}
	}
}

// ============================================================
// SetConnTime 辅助函数：在 OnSessionCreate 钩子中记录连接时间
// ============================================================

func SetConnTime(s *Session) {
	s.Set("_conn_time", time.Now())
}

// ============================================================
// UID 索引 — 通过 UID 查找 session（踢人、推送用）
// ============================================================

// UIDIndex UID → Session 的索引
// 用于通过 UID 查找在线玩家 session
type UIDIndex struct {
	srv *Server
}

func NewUIDIndex(srv *Server) *UIDIndex {
	return &UIDIndex{srv: srv}
}

// Find 通过 UID 查找在线 session
func (idx *UIDIndex) Find(uid string) *Session {
	idx.srv.mu.RLock()
	defer idx.srv.mu.RUnlock()

	for _, sess := range idx.srv.sessions {
		if GetUID(sess) == uid {
			return sess
		}
	}
	return nil
}

// KickByUID 踢掉指定 UID 的旧 session
func (idx *UIDIndex) KickByUID(uid string, reason string) {
	if old := idx.Find(uid); old != nil {
		SendError(old, ErrCodeUnauthorized, reason)
		old.Close()
	}
}

// ============================================================
// 辅助：用于 conn.go handshake 中的 auth payload 解析
// ============================================================

// ParseHandshakeAuth 从握手 body 中提取 auth payload
// body 格式: [2字节协议版本] + [可选 auth payload]
func ParseHandshakeAuth(body []byte) []byte {
	if len(body) <= 2 {
		return nil
	}
	return body[2:]
}

// EncodeHandshakeWithAuth 编码带 auth 的握手消息体
func EncodeHandshakeWithAuth(version uint16, authPayload []byte) []byte {
	buf := make([]byte, 2+len(authPayload))
	binary.BigEndian.PutUint16(buf[:2], version)
	copy(buf[2:], authPayload)
	return buf
}
