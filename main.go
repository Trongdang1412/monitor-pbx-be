package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

func writeErr(w http.ResponseWriter, err error) {
	log.Printf("lỗi: %v", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

// CORS để frontend chạy ở domain/cổng khác vẫn gọi được API.
// Đăng nhập dùng cookie, nên khi frontend khác origin phải đặt CORS_ORIGIN đúng địa chỉ frontend
// (ví dụ http://10.0.0.5:5173); với "*" trình duyệt không gửi cookie, chỉ dùng được khi cùng domain.
func cors(next http.Handler) http.Handler {
	origin := getenv("CORS_ORIGIN", "*")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		if origin != "*" {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Add("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s (%s)", r.Method, r.URL.RequestURI(), time.Since(start).Round(time.Millisecond))
	})
}

// parseSameSite đọc COOKIE_SAMESITE: lax (mặc định), strict, none.
// "none" chỉ cần khi frontend và backend khác site, và bắt buộc COOKIE_SECURE=true (HTTPS).
func parseSameSite(v string) http.SameSite {
	switch strings.ToLower(v) {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}

func main() {
	dsn := getenv("DATABASE_URL", fmt.Sprintf(
		"postgres://%s:%s@%s:%s/%s?sslmode=disable",
		getenv("DB_USER", "postgres"),
		getenv("DB_PASSWORD", ""),
		getenv("DB_HOST", "localhost"),
		getenv("DB_PORT", "5432"),
		getenv("DB_NAME", "monitor_pbx"),
	))

	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatalf("không tạo được kết nối DB: %v", err)
	}
	defer db.Close()

	api := &API{db: db}

	// Kết nối DB + tạo bảng chạy nền, không chặn HTTP server.
	// Bộ giả lập cuộc gọi (tùy chọn, SIMULATE=true) chỉ chạy sau khi DB sẵn sàng.
	go initDB(ctx, db, getenv("SEED", "false") == "true", func() {
		api.ready.Store(true)
		if getenv("SIMULATE", "false") == "true" {
			go runSimulator(ctx, db)
		}
	})

	// Phiên đăng nhập
	sessionTTL, err := time.ParseDuration(getenv("SESSION_TTL", "12h"))
	if err != nil {
		log.Fatalf("SESSION_TTL không hợp lệ: %v", err)
	}
	auth := NewAuth(db, sessionTTL,
		getenv("COOKIE_SECURE", "false") == "true", // bật "true" khi chạy HTTPS
		parseSameSite(getenv("COOKIE_SAMESITE", "lax")))
	go func() {
		for !api.ready.Load() { // chờ DB sẵn sàng rồi mới dọn phiên định kỳ
			time.Sleep(5 * time.Second)
		}
		auth.cleanupSessions(ctx, time.Hour)
	}()

	mux := http.NewServeMux()
	// Không cần đăng nhập
	mux.HandleFunc("GET /api/health", api.health)
	mux.HandleFunc("POST /api/login", auth.handleLogin)
	mux.HandleFunc("POST /api/logout", auth.handleLogout)
	// Cần đăng nhập (agent chỉ thấy cuộc gọi của máy lẻ mình)
	mux.HandleFunc("GET /api/me", auth.requireAuth(auth.handleMe))
	mux.HandleFunc("GET /api/customers", auth.requireAuth(api.customers))
	mux.HandleFunc("GET /api/hangup-causes", auth.requireAuth(api.hangupCauses))
	mux.HandleFunc("GET /api/ccu", auth.requireAuth(api.ccu))
	mux.HandleFunc("GET /api/ccu/history", auth.requireAuth(api.ccuHistory))
	mux.HandleFunc("GET /api/summary", auth.requireAuth(api.summary))
	mux.HandleFunc("GET /api/cdr", auth.requireAuth(api.cdrList))
	// Cần role admin trở lên
	mux.HandleFunc("GET /api/users", auth.requireRole(RoleAdmin, api.usersList))

	port := getenv("PORT", "8080")
	log.Printf("monitor-pbx-be đang chạy tại :%s", port)
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           cors(api.requireDB(mux)),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}
