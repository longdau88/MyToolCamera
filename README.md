# MyToolCamera

Công cụ quét và cấu hình **Camera IP hàng loạt qua mạng LAN** (Hikvision/Ezviz, Dahua/KBVision, Uniview và các dòng hỗ trợ ONVIF), viết bằng **Go (Golang) thuần** kết hợp giao diện web nhúng (`//go:embed`).

Chỉ cần **1 tệp `MyToolCamera.exe` duy nhất (~7.8 MB)** — kỹ thuật viên mang đi công trình bấm chạy trực tiếp, **không cần cài đặt phần mềm, không cần Node.js hay Go**.

---

## 1. Hướng dẫn sử dụng (Cho kỹ thuật viên)

### Bước 1: Khởi chạy ứng dụng
1. Cắm máy tính/laptop vào **cùng mạng LAN** với hệ thống camera.
2. Nháy đúp tệp **`MyToolCamera.exe`** (trong thư mục `dist/`).
3. Nếu **Windows Defender Firewall** hiện thông báo lần đầu, chọn **Private networks → Allow access** để công cụ phát được gói tin quét SADP và ONVIF.
4. Trình duyệt web sẽ **tự động mở** tại địa chỉ `http://localhost:3789` (nếu cổng `3789` đang bận, ứng dụng tự chọn cổng trống kế tiếp và hiển thị trên cửa sổ dòng lệnh).

> **Lưu ý:** Giữ cửa sổ dòng lệnh (`MyToolCamera.exe`) mở trong suốt quá trình thao tác. Khi dùng xong, nhấn `Ctrl + C` hoặc đóng cửa sổ đó để tắt máy chủ.

---

### Bước 2: Quản lý Hồ sơ dự án, Đồng bộ nhóm & Thiết lập vùng quét
1. **Thanh Hồ sơ dự án (góc trên bên phải)**:
   - Chọn dự án đang làm việc trong dropdown, bấm **`+ Thêm hồ sơ`** để tạo dự án mới, **`Lưu`** để lưu cấu hình + danh sách camera, **`Đồng bộ`** để cập nhật ngay các dự án đồng nghiệp vừa thêm, hoặc **`Quản lý`** để sửa/xóa/cấu hình đồng bộ nhóm.
   - **Cách chia sẻ hồ sơ dự án dùng chung cho cả công ty** (mở **`Quản lý → Cài đặt đồng bộ nhóm`**):
     - **Cách 1 — Thư mục dùng chung (NAS / LAN / OneDrive / Google Drive Desktop)**: Dán đường dẫn thư mục chung vào ô *Đường dẫn tệp/thư mục lưu dữ liệu chung* (ví dụ `\\192.168.1.10\KyThuat\mytoolcamera-data.json` hoặc thư mục OneDrive/Google Drive công ty). Mặc định lưu ra `mytoolcamera-data.json` ngay cạnh `MyToolCamera.exe`.
     - **Cách 2 — Đồng bộ Cloud qua Internet (đi công trình xa bằng 4G/Wi-Fi)**: Chọn **`Firebase Realtime Database`** hoặc **`HTTP JSON API`** và nhập URL + Token. Khi không có mạng vẫn chạy ngoại tuyến bình thường; có mạng bấm **Đồng bộ** là tự gộp 2 chiều (Smart Merge) không ghi đè mất dự án của nhau.
     - *Mẹo triển khai nhanh*: Chỉ cần cấu hình 1 lần rồi gửi chung 2 tệp **`MyToolCamera.exe` + `mytoolcamera-sync.json`** cho toàn bộ kỹ thuật viên trong công ty.
2. Mở mục **`Kết nối camera, vùng quét & Hồ sơ mẫu`**:
   - **Tài khoản / Mật khẩu chung**: Tài khoản quản trị camera (có nút hiện/ẩn mật khẩu).
   - **Cổng HTTP**: Mặc định `80`; thay đổi nếu camera dùng cổng web khác (`81`, `8080`, `8088`...).
   - **Card mạng LAN**: Giữ `Tất cả card mạng (SADP + ONVIF)` hoặc chọn card mạng nối trực tiếp tới switch camera.
   - **Dải Subnet nguồn** & **Phạm vi Host**: Dải IP quét sâu TCP (mặc định `.1 → .254`).
   - **Hồ sơ cấu hình mẫu (Presets)**: Chọn nhanh các mẫu có sẵn (*Nhà xưởng*, *Văn phòng*, *Tiết kiệm H.265*) hoặc bấm **`Lưu mẫu hiện tại`** để lưu toàn bộ cấu hình của riêng công trình.

---

### Bước 3: Quét camera, thêm IP thủ công hoặc nhập kế hoạch CSV
- **`Quét camera`**: Tự động quét 4 lớp song song (**Hikvision SADP UDP 37020**, **ONVIF WS-Discovery UDP 3702**, **quét cổng TCP + HTTP Banner**, **bảng ARP + OUI MAC**). Có thể bấm **`Dừng`** bất cứ lúc nào.
- **`+ Thêm IP`**: Nhập thủ công 1 hoặc nhiều địa chỉ (`IP` hoặc `IP:Port`) khi cần cấu hình camera qua VLAN/VPN mà gói tin broadcast không tới được.
- **`Mẫu CSV` / `Nhập CSV`**: Tải tệp mẫu CSV, điền sẵn `IP / MAC → NewIP + NewOSD + Gateway + Username/Password`, sau đó nạp vào để tự động gán kế hoạch cho cả công trình.
- **Tiện ích trực tiếp trên từng dòng camera**:
  - Bấm vào địa chỉ IP để mở giao diện web camera trong tab mới.
  - Biểu tượng **Copy**: sao chép nhanh IP.
  - Biểu tượng **Máy ảnh (Snapshot)**: chụp và xem ảnh thực tế từ camera ngay trong popup, đồng thời gõ và **Lưu OSD ngay** mà không cần dò dây.
  - Biểu tượng **Chìa khóa**: đặt tài khoản/mật khẩu/cổng/giao thức/IP đích **riêng** cho từng camera (xử lý nhanh những camera bị lỗi `401` khác mật khẩu chung).
- **Tìm kiếm, Lọc & Xuất Excel / CSV**: Lọc nhanh theo IP/MAC/Model/Serial/OSD, lọc theo hãng, *Chưa kích hoạt* hoặc *Chỉ xem mục lỗi*; bấm **`Xuất Excel`** để tải tệp **`.xlsx` chuẩn Microsoft Excel** gồm 2 sheet (*Danh sach Camera* đủ 22 cột có định dạng + *Tong quan* thống kê theo hãng/loại), hoặc **`Xuất CSV`** để lấy dữ liệu bảng phẳng.

---

### Bước 4: Thao tác hàng loạt theo 8 Tab chức năng

1. **Đổi IP & Gateway**:
   - Hỗ trợ 2 chế độ: **Giữ đuôi cũ (`.xx`)** hoặc **Tăng tuần tự (`+1` từ IP bắt đầu)**, kèm tùy chọn **DHCP**, **DNS 1 & DNS 2**, và ưu tiên IP riêng nhập từ CSV.
   - Tự động bôi đỏ cảnh báo `(Trùng)` ngay trên bảng và chặn nếu phát hiện trùng IP đích.
   - Hỗ trợ **Chỉ đổi Default Gateway** (giữ nguyên IP, Subnet mask và DNS).
2. **Mật khẩu & Kích hoạt**:
   - **Đổi mật khẩu hàng loạt** có thời gian nghỉ giữa các cam và tự đồng bộ lại mật khẩu chung khi đổi thành công toàn bộ.
   - **Kích hoạt camera mới (Activate)** cho thiết bị mới khui hộp (`Chưa kích hoạt`) qua Hikvision ISAPI / SADP UDP hoặc Dahua CGI.
3. **Đồng bộ giờ**:
   - Chỉnh giờ thủ công (tắt NTP) theo múi giờ GMT chọn trước (hỗ trợ `GMT+7`, `GMT+0` và múi giờ âm).
4. **FPS & Bitrate**:
   - Cấu hình đồng thời **Main stream** và **Sub stream** (FPS, Bitrate, VBR/CBR, I-frame, chuẩn nén H.264/H.265 cho sub-stream), tắt Dynamic Analysis và Motion Event; có nút preset nhanh 1 chạm.
5. **Tên OSD**:
   - Ghép tiền tố + ký tự ngăn cách hàng loạt, sửa từng ô trực tiếp hoặc xem ảnh **Snapshot** để đặt tên chính xác theo góc nhìn.
6. **Tracking PTZ**:
   - Phân loại *Camera cố định* / *Camera PTZ* / *Hai mắt*, chỉnh *Kênh PTZ (1–255)*, đọc trạng thái thực tế và bật/tắt Auto-Tracking hàng loạt.
7. **Motion Detection (Phát hiện chuyển động)**:
   - Đọc trạng thái thực tế và **Bật / Tắt Motion Detection hàng loạt** cho Hikvision ISAPI & Dahua/KBVision CGI (giữ nguyên vùng quét chuyển động hiện có trên camera).
   - Hỗ trợ tùy chỉnh **Độ nhạy (0–100)** và bật/tắt **Dynamic Analysis (khung xanh chuyển động)**.
8. **RTSP & ONVIF**:
   - Tự động sinh bảng link **RTSP Main & Sub** theo chuẩn từng hãng (có nút copy từng dòng hoặc copy tất cả) và gửi lệnh `OPTIONS` kiểm tra cổng RTSP sống/chết.
   - **Bật/Tắt ONVIF** hàng loạt và tùy chọn **tạo/cập nhật tài khoản ONVIF riêng** để gắn vào đầu ghi NVR khác hãng.
9. **Hệ thống & Báo cáo**:
   - **Ping / Kiểm tra Online** (đo độ trễ ms) và **Khởi động lại (Reboot)** hàng loạt.
   - **Sao lưu cấu hình (JSON)** từ camera ra file dự phòng và **Nạp file sao lưu** để đối chiếu.
   - **Lịch sử thao tác công trình** tự động lưu cục bộ kèm nút xuất file JSON.

---

### Biến môi trường tùy chọn khi chạy `.exe`

| Biến môi trường | Mặc định | Ý nghĩa |
| :--- | :--- | :--- |
| `PORT` | `3789` | Cổng HTTP ưu tiên khởi chạy trên `127.0.0.1` |
| `NO_OPEN` | *(trống)* | Đặt `NO_OPEN=1` nếu không muốn tự mở trình duyệt khi khởi động |
| `MYTOOLCAMERA_DATA_PATH` | *(cạnh `.exe`)* | Đường dẫn cố định tới tệp `mytoolcamera-data.json` dùng chung |
| `MYTOOLCAMERA_SYNC_URL` | *(trống)* | URL đồng bộ Cloud (Firebase / HTTP JSON API) |
| `MYTOOLCAMERA_SYNC_TOKEN` | *(trống)* | Token / Secret xác thực máy chủ đồng bộ Cloud |

```powershell
$env:PORT = "4000"
$env:NO_OPEN = "1"
.\dist\MyToolCamera.exe
```

---

## 2. Khả năng tương thích & Giới hạn mạng

| Hãng / Dòng camera | Quét LAN | Đổi IP / GW | Pass / Activate | Giờ / Video / OSD | Snapshot | Tracking / ONVIF | Reboot / RTSP / Backup |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **Hikvision / Ezviz / HiLook** | SADP + ONVIF + TCP | ISAPI + SADP + ONVIF | ISAPI / SADP | ISAPI | ISAPI | ISAPI | ISAPI / RTSP |
| **Dahua / KBVision / Imou** | ONVIF + TCP + ARP | CGI + ONVIF | CGI | CGI | CGI | CGI | CGI / RTSP |
| **Uniview & ONVIF khác** | ONVIF + TCP + ARP | ONVIF | — | — | ONVIF | ONVIF PTZ | ONVIF / RTSP |

> **Vì sao dùng Portable `.exe` thay vì deploy Vercel/Cloud?**
> Quét SADP (UDP 37020), ONVIF WS-Discovery (UDP 3702), đọc bảng ARP và kết nối thẳng IP nội bộ (`192.168.x.x`) bắt buộc phải chạy trực tiếp trên máy nằm cùng mạng LAN với camera.

---

## 3. Dành cho lập trình viên (Phát triển & Biên dịch)

### Yêu cầu môi trường
- **Go 1.24+** (**0 thư viện ngoài**, 100% Go standard library).

### Lệnh phát triển, kiểm thử & biên dịch
```powershell
# Chạy trực tiếp khi phát triển
go run .

# Kiểm tra tĩnh & chạy toàn bộ kiểm thử (13 bộ test kèm cụm camera giả lập)
go vet ./...
go test -v ./...

# Biên dịch file portable Windows 64-bit (hoặc nháy đúp build.bat)
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build -trimpath -ldflags="-s -w" -o dist\MyToolCamera.exe .
```

---

## 4. Kiến trúc & Cấu trúc thư mục

```text
MyToolCamera/
├── go.mod                        # Go module (0 dependency ngoài)
├── main.go                       # //go:embed public/*, tự tìm cổng rảnh & mở trình duyệt
├── build.bat                     # Script biên dịch nhanh dist\MyToolCamera.exe
├── public/                       # Giao diện Web UI (nhúng thẳng vào file .exe)
│   ├── index.html                # 8 tab chức năng, 3 modal (Snapshot, Thêm IP, Auth riêng)
│   ├── app.js                    # Logic UI, SSE, Presets, CSV Import/Export, History
│   ├── styles.css                # Thiết kế chuẩn 8pt Grid + chế độ Sáng/Tối
│   └── favicon.svg               # Biểu tượng ứng dụng
├── internal/
│   ├── model/types.go            # Struct dữ liệu & JSON contract
│   ├── netutil/network.go        # IP/mask, mở rộng subnet, OUI MAC, NIC & ARP
│   ├── httpauth/client.go        # HTTP client tự động Digest (MD5/SHA-256) & Basic Auth + binary
│   ├── protocol/
│   │   ├── onvif.go              # ONVIF WS-Discovery, SOAP WS-Security, Device/Net/PTZ/Snapshot/Stream/Reboot
│   │   ├── sadp.go               # Hikvision SADP UDP 37020 (Discovery, SetIP, Activate đa NIC)
│   │   ├── vendors.go            # Hikvision ISAPI & Dahua CGI (IP, GW, Tracking, Pass, Time, Video, OSD)
│   │   ├── motion.go             # Đọc & Bật/Tắt Motion Detection, độ nhạy & Dynamic Analysis
│   │   └── extended.go           # Reboot, Snapshot, Activate, ONVIF Enable/User, RTSP Test, Backup
│   ├── scanner/scanner.go        # Quét LAN đa luồng + làm giàu thông tin camera
│   ├── batch/manager.go          # Điều phối toàn bộ thao tác hàng loạt
│   ├── export/xlsx.go            # Bộ xuất tệp Excel (.xlsx) chuẩn OOXML thuần Go (2 sheet)
│   ├── storage/store.go          # Lưu trữ tệp dùng chung + Smart Merge + đồng bộ Cloud nhóm
│   ├── server/server.go          # HTTP API router, SSE, CSRF/Path Traversal guard & embed static FS
│   └── mockcam/farm.go           # Cụm 4 camera giả lập phục vụ kiểm thử
├── tests/
│   └── camera_tool_test.go       # 13 bộ kiểm thử đơn vị & tích hợp
└── dist/
    └── MyToolCamera.exe          # Tệp portable sau khi build (~7.8 MB)
```

---

## 5. API cục bộ & Bảo mật

| Method | Đường dẫn | Chức năng |
| :--- | :--- | :--- |
| `GET` | `/api/interfaces` | Liệt kê card mạng LAN IPv4 |
| `GET` | `/api/scan/progress` | Luồng SSE tiến độ quét thời gian thực |
| `POST` | `/api/scan` / `/api/scan/stop` | Quét mạng LAN / Hủy lượt quét |
| `POST` | `/api/batch/ip/preview` / `apply` | Xem trước & áp dụng đổi IP (giữ đuôi / tuần tự / tùy chỉnh CSV / DHCP) |
| `POST` | `/api/batch/gateway` | Chỉ đổi Default Gateway |
| `POST` | `/api/batch/password` | Đổi mật khẩu hàng loạt |
| `POST` | `/api/batch/activate` | Kích hoạt camera mới khui hộp (ISAPI / SADP / Dahua) |
| `POST` | `/api/batch/time` | Đồng bộ giờ thủ công (tắt NTP) |
| `POST` | `/api/batch/video` | Cấu hình Main/Sub FPS, Bitrate, I-frame, Codec & Motion |
| `POST` | `/api/batch/osd` | Đổi tên OSD hiển thị trên hình |
| `POST` | `/api/batch/tracking/status` / `tracking` | Đọc trạng thái & bật/tắt Tracking PTZ |
| `POST` | `/api/batch/motion/status` / `motion` | Đọc trạng thái & bật/tắt Motion Detection (+ độ nhạy & Dynamic Analysis) |
| `POST` | `/api/batch/onvif` | Bật/tắt ONVIF & tạo tài khoản ONVIF |
| `POST` | `/api/batch/rtsp/test` | Tạo link RTSP Main/Sub & kiểm tra kết nối cổng RTSP |
| `POST` | `/api/batch/ping` | Kiểm tra Ping TCP & độ trễ (ms) |
| `POST` | `/api/batch/reboot` | Khởi động lại camera hàng loạt |
| `POST` | `/api/batch/backup` | Sao lưu cấu hình thực tế từ camera |
| `POST` | `/api/camera/snapshot` | Lấy ảnh chụp nhanh JPEG từ 1 camera |
| `POST` | `/api/export/xlsx` | Xuất tệp Excel `.xlsx` (2 sheet: Danh sách Camera & Tổng quan) |
| `GET/POST` | `/api/storage/state`, `save`, `sync`, `config` | Đọc, lưu, gộp thông minh và đồng bộ Hồ sơ dự án nhóm (tệp chung / Cloud) |

**Cơ chế bảo mật tích hợp**: Chỉ lắng nghe `127.0.0.1`, chống CSRF cục bộ (`Origin` + bắt buộc `Content-Type: application/json`), giới hạn JSON body 2 MB, chặn path traversal (`..` / `%2e%2e`), escape XML cho toàn bộ chuỗi mật khẩu/OSD/SADP và escape HTML chống XSS.

---

## 6. Xử lý sự cố thường gặp

- **Quét không ra camera**: Kiểm tra cáp LAN/VLAN, tạm tắt VPN đang chiếm định tuyến và cho phép `MyToolCamera.exe` qua **Windows Defender Firewall (Private)**.
- **Lỗi `HTTP 401` / `403`**: Kiểm tra tài khoản chung hoặc bấm biểu tượng **Chìa khóa** trên từng dòng để gán mật khẩu riêng; với Hikvision đời mới cần bật xác thực `Digest` cho ISAPI/ONVIF.
- **Không tải được Snapshot**: Kiểm tra lại mật khẩu camera, chọn đúng hãng trong popup Cấu hình riêng (biểu tượng Chìa khóa) hoặc kiểm tra cổng HTTP.
- **Đổi IP sang lớp mạng khác xong không thao tác tiếp được**: Đổi IP card mạng laptop sang cùng lớp mạng mới của camera rồi bấm **Ping** hoặc **Quét camera** lại.
