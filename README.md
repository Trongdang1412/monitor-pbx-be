# monitor-pbx-be

Backend Go (>= 1.25) cho Monitor PBX, dùng PostgreSQL.

HTTP server chạy ngay khi khởi động, kể cả khi DB chưa sẵn sàng. Backend tự thử kết nối DB
mỗi 5 giây và tự tạo bảng nếu chưa có. Trong lúc chờ, mọi API trả `503` (frontend hiện thông báo
và tự thử lại). `GET /api/health` trả `200` khi DB sẵn sàng, dùng làm readiness probe.
Chỉ cần tạo sẵn một database rỗng, không phải chạy file SQL bằng tay.

## Build & chạy

```bash
CGO_ENABLED=0 go build -o monitor-pbx-be .
DB_HOST=localhost DB_USER=postgres DB_PASSWORD=secret DB_NAME=monitor_pbx SEED=true \
  ADMIN_PASSWORD='mat-khau-dai-it-nhat-12-ky-tu' ./monitor-pbx-be
```

## Biến môi trường

| Biến | Mặc định | Ghi chú |
|---|---|---|
| `PORT` | `8080` | Cổng HTTP |
| `DB_HOST` / `DB_PORT` | `localhost` / `5432` | Trong container không dùng `localhost` |
| `DB_NAME` | `monitor_pbx` | |
| `DB_USER` / `DB_PASSWORD` | `postgres` / rỗng | |
| `DATABASE_URL` | — | Nếu đặt sẽ thay cho các biến `DB_*` |
| `SEED` | `false` | `true` = nạp dữ liệu mẫu nếu DB chưa có dữ liệu |
| `SIMULATE` | `false` | `true` = giả lập cuộc gọi để CCU thay đổi realtime |
| `CORS_ORIGIN` | `*` | Frontend khác origin: đặt đúng địa chỉ frontend (với `*` trình duyệt không gửi cookie đăng nhập) |
| `ADMIN_USERNAME` | `superadmin` | Chỉ dùng khi bảng `users` còn trống |
| `ADMIN_PASSWORD` | — | Tạo superadmin đầu tiên khi bảng `users` còn trống (≥ 12 ký tự) |
| `SESSION_TTL` | `12h` | Thời gian sống của phiên đăng nhập |
| `COOKIE_SECURE` | `false` | `true` khi chạy HTTPS |
| `COOKIE_SAMESITE` | `lax` | `none` chỉ khi frontend và backend khác site (cần `COOKIE_SECURE=true`) |

File SQL (`db/schema.sql`, `db/seed.sql`) được nhúng sẵn trong binary.

## Đăng nhập và phân quyền

Đăng nhập bằng cookie phiên `pbx_session` (HttpOnly). DB chỉ lưu SHA-256 của token, mật khẩu băm bằng bcrypt.

| Role | Dữ liệu được xem | Quản lý tài khoản |
|---|---|---|
| `superadmin` | Toàn bộ | Mọi tài khoản |
| `admin` | Toàn bộ | `viewer`, `agent` |
| `viewer` | Toàn bộ | Không |
| `agent` | Chỉ cuộc gọi có `caller`/`callee` = máy lẻ (`extension`) của mình | Không |

Mọi API dưới đây (trừ `health`, `login`, `logout`) trả `401` khi chưa đăng nhập.

## API

| Path | Tham số |
|---|---|
| `GET /api/health` | |
| `POST /api/login` | body JSON `username`, `password` |
| `POST /api/logout` | |
| `GET /api/me` | |
| `GET /api/users` | chỉ `admin` trở lên |
| `GET /api/customers` | |
| `GET /api/hangup-causes` | |
| `GET /api/ccu` | |
| `GET /api/ccu/history` | `from`, `to` (RFC3339), `customer_id` |
| `GET /api/summary` | `from`, `to`, `customer_id` |
| `GET /api/cdr` | `from`, `to`, `customer_id`, `caller`, `callee`, `hangup_cause`, `hangup_side`, `duration_min/max`, `connecting_min/max`, `fee_min/max`, `page`, `page_size` |

ASR = cuộc gọi có `duration > 0` / tổng cuộc gọi × 100. ACD = tổng `duration` / số cuộc gọi thành công.
