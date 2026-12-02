package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const sessionCookieName = "pbx_session"

// Các role hợp lệ, khớp với CHECK của bảng users
const (
	RoleSuperadmin = "superadmin"
	RoleAdmin      = "admin"
	RoleViewer     = "viewer"
	RoleAgent      = "agent"
)

// Cấp bậc role: số lớn hơn = quyền cao hơn.
// viewer và agent cùng cấp; khác nhau ở phạm vi dữ liệu được xem.
var roleLevel = map[string]int{
	RoleSuperadmin: 3,
	RoleAdmin:      2,
	RoleViewer:     1,
	RoleAgent:      1,
}

// User là thông tin người dùng đang đăng nhập (không chứa password_hash).
type User struct {
	ID        int     `json:"id"`
	Username  string  `json:"username"`
	FullName  *string `json:"full_name"`
	Role      string  `json:"role"`
	Extension *string `json:"extension"`
}

type userCtxKey struct{}

// currentUser lấy user mà requireAuth đã gắn vào request.
func currentUser(r *http.Request) *User {
	u, _ := r.Context().Value(userCtxKey{}).(*User)
	return u
}

// agentExtension: nếu user là agent thì trả về số máy lẻ và true (cần lọc dữ liệu).
func agentExtension(r *http.Request) (string, bool) {
	u := currentUser(r)
	if u == nil || u.Role != RoleAgent {
		return "", false
	}
	if u.Extension == nil {
		return "", true // không có máy lẻ: lọc theo chuỗi rỗng => không thấy gì
	}
	return *u.Extension, true
}

type Auth struct {
	db           *pgxpool.Pool
	ttl          time.Duration // thời gian sống của một phiên
	secureCookie bool          // true khi chạy HTTPS
	sameSite     http.SameSite
	dummyHash    []byte // dùng khi username không tồn tại, để thời gian phản hồi như nhau
}

func NewAuth(db *pgxpool.Pool, ttl time.Duration, secureCookie bool, sameSite http.SameSite) *Auth {
	dummy, err := bcrypt.GenerateFromPassword([]byte("khong-dung-de-dang-nhap"), 12)
	if err != nil {
		log.Fatalf("không tạo được dummy hash: %v", err)
	}
	return &Auth{db: db, ttl: ttl, secureCookie: secureCookie, sameSite: sameSite, dummyHash: dummy}
}

// hashToken: DB chỉ lưu SHA-256 của token, không lưu token gốc.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if len(host) > 45 {
		host = host[:45]
	}
	return host
}

func (a *Auth) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true, // JavaScript không đọc được cookie
		Secure:   a.secureCookie,
		SameSite: a.sameSite,
	})
}

func (a *Auth) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.secureCookie,
		SameSite: a.sameSite,
	})
}

// POST /api/login  body: {"username": "...", "password": "..."}
func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Dữ liệu gửi lên không hợp lệ"})
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Vui lòng nhập tên đăng nhập và mật khẩu"})
		return
	}

	ctx := r.Context()
	var u User
	var passwordHash string
	var active bool
	err := a.db.QueryRow(ctx,
		`SELECT id, username, full_name, role, extension, password_hash, is_active
		 FROM users WHERE lower(username) = lower($1)`, username).
		Scan(&u.ID, &u.Username, &u.FullName, &u.Role, &u.Extension, &passwordHash, &active)

	// Cùng một thông báo cho "sai tên" và "sai mật khẩu" để không lộ username nào tồn tại
	invalid := map[string]string{"error": "Sai tên đăng nhập hoặc mật khẩu"}
	if errors.Is(err, pgx.ErrNoRows) {
		bcrypt.CompareHashAndPassword(a.dummyHash, []byte(req.Password)) // giữ thời gian phản hồi như khi user tồn tại
		writeJSON(w, http.StatusUnauthorized, invalid)
		return
	}
	if err != nil {
		log.Printf("login: lỗi truy vấn user: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Lỗi máy chủ"})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)) != nil {
		writeJSON(w, http.StatusUnauthorized, invalid)
		return
	}
	if !active {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Tài khoản đã bị khoá"})
		return
	}

	// Nếu trình duyệt đang giữ phiên cũ thì huỷ, luôn cấp token mới khi đăng nhập
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		a.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(c.Value))
	}

	token := rand.Text() // 128 bit ngẫu nhiên
	expires := time.Now().Add(a.ttl)
	userAgent := r.UserAgent()
	if len(userAgent) > 500 {
		userAgent = userAgent[:500]
	}
	if _, err := a.db.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at, ip, user_agent)
		 VALUES ($1, $2, $3, $4, $5)`,
		hashToken(token), u.ID, expires, clientIP(r), userAgent); err != nil {
		log.Printf("login: lỗi tạo phiên: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Lỗi máy chủ"})
		return
	}
	if _, err := a.db.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, u.ID); err != nil {
		log.Printf("login: không cập nhật được last_login_at: %v", err)
	}

	a.setSessionCookie(w, token, expires)
	writeJSON(w, http.StatusOK, u)
}

// POST /api/logout
func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		if _, err := a.db.Exec(r.Context(),
			`DELETE FROM sessions WHERE token_hash = $1`, hashToken(c.Value)); err != nil {
			log.Printf("logout: lỗi xoá phiên: %v", err)
		}
	}
	a.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/me: trả về user đang đăng nhập (frontend gọi khi tải trang)
func (a *Auth) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r))
}

// requireAuth chặn request chưa đăng nhập, phiên hết hạn hoặc tài khoản bị khoá.
func (a *Auth) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookieName)
		if err != nil || c.Value == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Chưa đăng nhập"})
			return
		}

		var u User
		err = a.db.QueryRow(r.Context(),
			`SELECT u.id, u.username, u.full_name, u.role, u.extension
			 FROM sessions s JOIN users u ON u.id = s.user_id
			 WHERE s.token_hash = $1 AND s.expires_at > now() AND u.is_active`,
			hashToken(c.Value)).
			Scan(&u.ID, &u.Username, &u.FullName, &u.Role, &u.Extension)
		if errors.Is(err, pgx.ErrNoRows) {
			a.clearSessionCookie(w)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Phiên đăng nhập đã hết hạn"})
			return
		}
		if err != nil {
			log.Printf("auth: lỗi kiểm tra phiên: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Lỗi máy chủ"})
			return
		}

		next(w, r.WithContext(context.WithValue(r.Context(), userCtxKey{}, &u)))
	}
}

// requireRole: như requireAuth, thêm điều kiện role phải đạt tối thiểu minRole.
func (a *Auth) requireRole(minRole string, next http.HandlerFunc) http.HandlerFunc {
	return a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if roleLevel[currentUser(r).Role] < roleLevel[minRole] {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Bạn không có quyền thực hiện thao tác này"})
			return
		}
		next(w, r)
	})
}

// cleanupSessions xoá phiên hết hạn định kỳ để bảng sessions không phình to.
func (a *Auth) cleanupSessions(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if tag, err := a.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`); err != nil {
			log.Printf("dọn phiên: %v", err)
		} else if n := tag.RowsAffected(); n > 0 {
			log.Printf("dọn phiên: đã xoá %d phiên hết hạn", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// bootstrapSuperadmin tạo tài khoản superadmin đầu tiên khi bảng users còn trống.
// Mật khẩu lấy từ biến môi trường ADMIN_PASSWORD, không bao giờ ghi trong code.
func bootstrapSuperadmin(ctx context.Context, db *pgxpool.Pool) error {
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	password := getenv("ADMIN_PASSWORD", "")
	if password == "" {
		log.Println("CẢNH BÁO: chưa có tài khoản nào. Đặt ADMIN_PASSWORD (và ADMIN_USERNAME) rồi khởi động lại để tạo superadmin.")
		return nil
	}
	if len(password) < 12 {
		log.Println("CẢNH BÁO: ADMIN_PASSWORD phải dài ít nhất 12 ký tự, chưa tạo superadmin.")
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	username := getenv("ADMIN_USERNAME", "superadmin")
	if _, err := db.Exec(ctx,
		`INSERT INTO users (username, password_hash, full_name, role) VALUES ($1, $2, 'Quản trị hệ thống', 'superadmin')`,
		username, string(hash)); err != nil {
		return err
	}
	log.Printf("Đã tạo tài khoản superadmin %q", username)
	return nil
}
