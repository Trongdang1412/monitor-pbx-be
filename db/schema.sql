-- Schema cho Monitor PBX (PostgreSQL)
-- Backend tự chạy file này khi khởi động; an toàn khi chạy lại (không xoá dữ liệu).

-- Khách hàng (KH)
CREATE TABLE IF NOT EXISTS customers (
    id             SERIAL PRIMARY KEY,
    code           VARCHAR(20)  NOT NULL UNIQUE,
    name           VARCHAR(100) NOT NULL,
    rate_per_min   NUMERIC(10,2) NOT NULL DEFAULT 800   -- Giá cước VND / phút
);

-- Call Detail Record
CREATE TABLE IF NOT EXISTS cdr (
    id                   BIGSERIAL PRIMARY KEY,
    customer_id          INT REFERENCES customers(id),
    caller               VARCHAR(30) NOT NULL,          -- Số gọi đi
    callee               VARCHAR(30) NOT NULL,          -- Số bị gọi
    start_time           TIMESTAMPTZ NOT NULL,          -- Thời điểm bắt đầu cuộc gọi
    answer_time          TIMESTAMPTZ,                   -- Thời điểm nhấc máy (NULL nếu không nghe)
    end_time             TIMESTAMPTZ NOT NULL,          -- Thời điểm kết thúc
    connecting_duration  INT NOT NULL DEFAULT 0,        -- Thời gian đổ chuông/kết nối (giây)
    duration             INT NOT NULL DEFAULT 0,        -- Thời gian đàm thoại (billsec, giây)
    hangup_cause         VARCHAR(50) NOT NULL,          -- NORMAL_CLEARING, USER_BUSY, ...
    hangup_side          VARCHAR(10) NOT NULL,          -- CALLER / CALLEE / SYSTEM
    fee                  NUMERIC(12,2) NOT NULL DEFAULT 0  -- Cước phí (VND)
);

CREATE INDEX IF NOT EXISTS idx_cdr_start_time  ON cdr (start_time);
CREATE INDEX IF NOT EXISTS idx_cdr_customer    ON cdr (customer_id);
CREATE INDEX IF NOT EXISTS idx_cdr_caller      ON cdr (caller);
CREATE INDEX IF NOT EXISTS idx_cdr_callee      ON cdr (callee);

-- Cuộc gọi đang diễn ra (dùng để tính CCU realtime)
CREATE TABLE IF NOT EXISTS active_calls (
    id           BIGSERIAL PRIMARY KEY,
    customer_id  INT REFERENCES customers(id),
    caller       VARCHAR(30) NOT NULL,
    callee       VARCHAR(30) NOT NULL,
    start_time   TIMESTAMPTZ NOT NULL DEFAULT now(),
    state        VARCHAR(20) NOT NULL DEFAULT 'ANSWERED'  -- RINGING / ANSWERED
);

-- Tài khoản đăng nhập
-- Cấp bậc role (cao -> thấp): superadmin > admin > viewer, agent
--   superadmin: xem toàn bộ, quản lý mọi tài khoản
--   admin     : xem toàn bộ, chỉ quản lý viewer và agent
--   viewer    : xem toàn bộ
--   agent     : chỉ xem cuộc gọi có caller hoặc callee = extension của mình
CREATE TABLE IF NOT EXISTS users (
    id            SERIAL PRIMARY KEY,
    username      VARCHAR(50)  NOT NULL,
    password_hash TEXT         NOT NULL,              -- bcrypt, không lưu mật khẩu thô
    full_name     VARCHAR(100),
    role          VARCHAR(20)  NOT NULL
                  CHECK (role IN ('superadmin', 'admin', 'viewer', 'agent')),
    extension     VARCHAR(30),                        -- số máy lẻ, bắt buộc với agent
    is_active     BOOLEAN      NOT NULL DEFAULT TRUE, -- khoá tài khoản thay vì xoá
    last_login_at TIMESTAMPTZ,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT users_agent_needs_extension CHECK (role <> 'agent' OR extension IS NOT NULL)
);

-- Tên đăng nhập không phân biệt hoa thường
CREATE UNIQUE INDEX IF NOT EXISTS users_username_lower_key ON users (lower(username));

-- Phiên đăng nhập: trình duyệt giữ token trong cookie HttpOnly, DB chỉ lưu SHA-256 của token
CREATE TABLE IF NOT EXISTS sessions (
    token_hash BYTEA       PRIMARY KEY,
    user_id    INT         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    ip         VARCHAR(45),
    user_agent TEXT
);

CREATE INDEX IF NOT EXISTS sessions_user_id_idx    ON sessions (user_id);
CREATE INDEX IF NOT EXISTS sessions_expires_at_idx ON sessions (expires_at);
