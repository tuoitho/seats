# Seats

Ứng dụng đăng ký sự kiện giới hạn số chỗ: người tổ chức tạo sự kiện với sức chứa nhất định, người tham dự đăng ký chỗ; khi hết chỗ, người đăng ký mới sẽ tự động vào danh sách chờ (waitlist); khi có người hủy chỗ, người đứng đầu danh sách chờ sẽ được tự động đôn lên xác nhận tham dự.

**Tech stack:** Go 1.25 (`net/http`, `net/smtp`, `pgx/v5`, `sqlc`) · PostgreSQL 16 · Mailpit (local SMTP inbox) · React 19 + TypeScript (Vite) · Docker Compose.

---

## 1. Cài đặt và chạy ứng dụng

### Chạy nhanh bằng 1 lệnh

```bash
docker compose up
```

Nếu muốn build trực tiếp từ mã nguồn trên máy, chạy:

```bash
docker compose up --build
```

Sau khi khởi động:

- **Ứng dụng:** [http://localhost:8080](http://localhost:8080) (schema database và dữ liệu mẫu được tự động khởi tạo ở lần chạy đầu tiên)
- **Hộp thư Mailpit (xem email gửi đi):** [http://localhost:8025](http://localhost:8025) (lưu toàn bộ email xác nhận đăng ký, link hủy chỗ, biên nhận hủy và email thông báo tự động đôn từ waitlist)

Để xóa sạch dữ liệu và chạy lại từ đầu:

```bash
docker compose down -v
```

### Kịch bản dùng thử nhanh

1. Mở [http://localhost:8080](http://localhost:8080) và chọn sự kiện **Distributed Systems Roundtable** (2/2 chỗ đã kín, có 2 người đang ở waitlist: Edsger #1, Margaret #2).
2. Mở link hủy của Barbara: [http://localhost:8080/cancel/demo-roundtable-barbara](http://localhost:8080/cancel/demo-roundtable-barbara) và bấm xác nhận hủy.
3. Quay lại trang sự kiện: **Edsger** đã tự động chuyển lên danh sách xác nhận (Confirmed), **Margaret** lên vị trí waitlist #1.
4. Mở Mailpit tại [http://localhost:8025](http://localhost:8025) để xem email biên nhận hủy gửi cho Barbara và email thông báo đã có chỗ gửi cho Edsger.

Các người tham dự mẫu có sẵn link hủy cố định (chỉ phục vụ demo, đồng thời được in trong log của container `app`):

- [http://localhost:8080/cancel/demo-roundtable-barbara](http://localhost:8080/cancel/demo-roundtable-barbara) (Confirmed → hủy sẽ tự động đôn Edsger lên)
- [http://localhost:8080/cancel/demo-roundtable-leslie](http://localhost:8080/cancel/demo-roundtable-leslie) (Confirmed)
- [http://localhost:8080/cancel/demo-roundtable-edsger](http://localhost:8080/cancel/demo-roundtable-edsger) (Waitlist #1)
- [http://localhost:8080/cancel/demo-roundtable-margaret](http://localhost:8080/cancel/demo-roundtable-margaret) (Waitlist #2)
- [http://localhost:8080/cancel/demo-meetup-grace](http://localhost:8080/cancel/demo-meetup-grace), [http://localhost:8080/cancel/demo-workshop-ada](http://localhost:8080/cancel/demo-workshop-ada), [http://localhost:8080/cancel/demo-workshop-alan](http://localhost:8080/cancel/demo-workshop-alan)

---

## 2. Các giả định (Assumptions)

- **Không có hệ thống tài khoản:** Bất kỳ ai cũng có thể tạo sự kiện và đăng ký tham dự. Xác thực cho người tổ chức (organizer auth) nằm ngoài phạm vi thời gian làm bài.
- **Quyền hủy chỗ dựa trên link bí mật chứa token (Cancel link):** Mỗi lượt đăng ký sinh ra một link hủy ngẫu nhiên không thể đoán trước, được gửi qua email (xem tại Mailpit [http://localhost:8025](http://localhost:8025)) và hiển thị 1 lần trên màn hình xác nhận để thuận tiện kiểm thử nhanh.
- **Mỗi email chỉ có 1 lượt đăng ký đang hoạt động cho mỗi sự kiện**, so sánh không phân biệt hoa thường sau khi cắt khoảng trắng (trim). Sau khi hủy, email đó có thể đăng ký lại và sẽ xếp ở cuối hàng đợi.
- **Tên người tham dự hiển thị công khai** trên trang sự kiện (theo yêu cầu hiển thị danh sách attendee và waitlist). Địa chỉ email **không bao giờ** bị lộ ra ở bất kỳ API công khai nào.
- **Sức chứa (capacity) cố định** sau khi tạo. Không hỗ trợ sửa hoặc xóa sự kiện trong phiên bản này.
- **Đóng đăng ký khi sự kiện bắt đầu.** Việc hủy chỗ vẫn được phép (đề bài không cấm), nên hủy sát giờ vẫn có thể đôn người tiếp theo trong waitlist lên.
- **Waitlist không giới hạn số lượng** và tuân thủ nghiêm ngặt thứ tự đến trước được trước (FIFO). Việc đôn từ waitlist diễn ra tức thì và tự động, không có bước "gửi lời mời chờ xác nhận".
- **Thời gian:** Lưu dưới dạng UTC trong database và hiển thị theo múi giờ cục bộ của trình duyệt người xem. Form tạo sự kiện nhận thời gian theo múi giờ máy của người tổ chức.
- **Giới hạn dữ liệu đầu vào:** Tiêu đề 1–200 ký tự, tên 1–120 ký tự, email ≤ 254 ký tự, sức chứa 1–100.000, thời gian tổ chức phải ở tương lai.

---

## 3. Quyết định kỹ thuật và Trade-offs

**Tính đúng đắn khi có truy cập đồng thời (concurrency) là bài toán cốt lõi.** Hai tình huống tranh chấp kinh điển là *"tranh ghế cuối cùng"* (overbooking) và *"vừa hủy vừa có người mới đăng ký"* (waitlist phải luôn được ưu tiên hơn người mới). Phần lớn thời gian thiết kế được tập trung vào đây.

- **Khóa theo dòng sự kiện (`SELECT … FROM events WHERE id = $1 FOR UPDATE`):** Mọi thao tác đăng ký và hủy chỗ đều chạy trong transaction, luôn khóa dòng `events` trước rồi mới đếm và ghi dữ liệu. Các thao tác trên cùng một sự kiện được tuần tự hóa, trong khi các sự kiện khác nhau vẫn chạy song song bình thường. Thứ tự khóa luôn cố định (*dòng `events` → dòng `registrations`*), giúp triệt tiêu nguy cơ deadlock giữa đăng ký và hủy.
  - *Phương án khác đã cân nhắc:* Isolation level `SERIALIZABLE` đòi hỏi viết vòng lặp retry cho mọi thao tác ghi; dùng cột bộ đếm kèm optimistic locking (version check) tăng độ phức tạp và dễ sót nhánh lỗi. Ở quy mô ứng dụng đăng ký sự kiện, khóa theo từng sự kiện cho code gọn, dễ chứng minh tính đúng đắn mà chi phí hiệu năng không đáng kể.
- **Thứ tự FIFO dùng cột `BIGSERIAL id`, không dùng `created_at`:** Dòng đăng ký chỉ được insert khi đã giữ khóa của sự kiện, nên giá trị sequence tăng dần phản ánh chính xác thứ tự nhận khóa. Ngược lại, `created_at DEFAULT now()` lấy thời điểm *bắt đầu transaction*, có thể nhỏ hơn một lượt đăng ký đã commit trước đó và gây sai thứ tự hàng đợi (xem thêm mục *Ghi chú sử dụng AI*).
- **Chống hủy trùng (Double-cancel safety):** Luồng hủy luôn đọc lại trạng thái bản ghi *sau khi đã giữ khóa* và từ chối nếu bản ghi đã bị hủy trước đó. Nhờ vậy, hai request bấm hủy cùng lúc vào cùng 1 link không thể cùng "nhả ghế" và đôn nhầm 2 người từ waitlist lên.
- **Tính số ghế còn lại thay vì lưu biến đếm:** `seats_left` được tính trực tiếp từ `COUNT(*)` các bản ghi `confirmed` (được hỗ trợ bởi index `(event_id, status, id)`), tránh hoàn toàn lỗi lệch bộ đếm giữa thực tế và cache/counter.
- **Bảo mật cancel token:** Sinh 32 byte ngẫu nhiên (mã hóa base64url), trong database chỉ lưu mã băm **SHA-256** nên lộ DB cũng không lộ link hủy.
- **Quy trình hủy 2 bước (`GET` xem trước → `POST` xác nhận):** Trình duyệt email và các bot quét link thường tự động prefetch đường dẫn `GET`. Nếu hủy ngay khi `GET`, người dùng có thể bị hủy chỗ ngoài ý muốn.

---

## 4. Tính năng mở rộng (Extra feature) — Vì sao chọn

**Tính năng đã thêm:** Thông báo email tin cậy theo mẫu **Transactional Outbox** kết hợp **Mailpit** (local SMTP inbox tại [http://localhost:8025](http://localhost:8025)).

- **Lý do chọn:** Trong bài toán waitlist tự động, nếu thiếu kênh thông báo thì người được đôn từ waitlist lên sẽ không biết mình đã có chỗ, đồng thời người đăng ký cũng cần một kênh thực tế để nhận link hủy chỗ khi hệ thống không yêu cầu tạo tài khoản. Mailpit giúp người đánh giá kiểm chứng toàn bộ luồng email ngay trên máy bằng `docker compose up` mà không cần cấu hình SMTP thật hay API key.
- **Cách triển khai:** Thay vì gọi SMTP trực tiếp trong HTTP handler (dễ gây chậm, giữ khóa DB lâu hoặc mất email khi SMTP gián đoạn), mọi email (xác nhận đăng ký, vào waitlist, biên nhận hủy, thông báo được đôn chỗ) đều được ghi vào bảng `email_outbox` **trong cùng transaction** với thao tác đặt/hủy chỗ. Một background worker (`internal/outbox`) dùng `FOR UPDATE SKIP LOCKED` kèm lease 30 giây (tính theo `now()` của PostgreSQL để tránh lệch đồng hồ giữa app và DB) để gửi SMTP ngoài transaction, retry theo exponential backoff (`2s, 4s, 8s, 16s`, tối đa 5 lần), và **xóa nội dung `payload` sau khi gửi xong** để không lưu tồn link hủy dạng thô trong database.

---

## 5. Những phần chưa làm & hướng phát triển tiếp theo

- **Nhà cung cấp email production:** Tích hợp SMTP có TLS/Auth (hoặc API như Resend/SES), cấu hình DKIM/SPF, xử lý bounce webhook và công cụ replay các bản ghi `failed` (dead-letter) trong `email_outbox`.
- **Chống lạm dụng (Abuse protection):** Thêm rate limiting và xác thực email khi đăng ký (hiện tại bất kỳ ai cũng có thể điền email bất kỳ hoặc spam làm đầy waitlist).
- **Tài khoản người tổ chức (Organizer accounts):** Giao diện quản trị xem danh sách email người tham dự, chỉnh sửa/xóa sự kiện và thay đổi sức chứa (khi tăng sức chứa sẽ tự động đôn tương ứng số người từ waitlist trong cùng transaction).
- **Versioned migrations & cấu hình chuẩn hóa:** Chuyển sang `goose`/`golang-migrate` và cấu hình tách biệt rõ ràng theo môi trường.
- **Trải nghiệm thời gian thực & phân trang:** Phân trang danh sách sự kiện và cập nhật số ghế còn lại theo thời gian thực (polling hoặc SSE).

---

## 6. Thời gian thực hiện

- **Sử dụng AI để phân tích yêu cầu, đưa ra những quyết định kỹ thuật:** ~60 phút
- **Implement bản thiết kế bằng baseline của agent:** ~20 phút
- **Tổng thời gian:** ~80 phút

---

## 7. Ghi chú sử dụng AI (AI Usage Notes)

1. **Sắp xếp FIFO bằng `(created_at, id)` bị sai dưới tải đồng thời.**
   - *AI đề xuất:* Thiết kế ban đầu và code AI sinh ra sắp xếp waitlist theo `created_at` (dùng `id` làm tie-breaker) và tính vị trí waitlist dựa trên điều kiện đó.
   - *Vì sao sai:* Nhìn qua có vẻ hợp lý, nhưng trong PostgreSQL, `created_at DEFAULT now()` là thời điểm **bắt đầu transaction**, không phải thời điểm transaction giành được khóa `FOR UPDATE`. Một request đến sớm hơn nhưng phải chờ khóa sẽ có `created_at` nhỏ hơn một request đã commit xong và đã nhận số thứ tự, dẫn đến trùng vị trí hoặc nhảy hàng trong waitlist.
   - *Giải pháp thay thế:* Đổi khóa sắp xếp hàng đợi sang cột `BIGSERIAL id` (chỉ được gán khi đang giữ khóa dòng sự kiện) và viết test concurrency để khóa chặt lỗi này. Khi thử đổi ngược về `created_at`, test fail ngay với dãy vị trí bị trùng kiểu `[1 1 3 4 4 4 5 …]`.
2. **Cài thừa extension `pgcrypto` trong schema.**
   - *AI đề xuất:* Khởi đầu file schema bằng `CREATE EXTENSION pgcrypto` chỉ để gọi `gen_random_uuid()`.
   - *Vì sao không cần thiết:* `gen_random_uuid()` đã được tích hợp sẵn trong nhân PostgreSQL từ phiên bản 13. Việc gọi `CREATE EXTENSION` đòi hỏi thêm quyền trên database không cần thiết.
   - *Giải pháp thay thế:* Gỡ bỏ `pgcrypto` để schema gọn hơn và giảm quyền yêu cầu đối với user database.

**Những điểm không tin tưởng hoàn toàn vào AI và đã tự kiểm chứng:**

- **Hiệu lực của các concurrency test:** Tự cố tình tháo khóa `FOR UPDATE` và bước kiểm tra double-cancel để xác nhận bộ test thực sự báo fail (bỏ `FOR UPDATE` làm 5 ghế bị overbook thành 10 người xác nhận).
- **Ranh giới bảo mật dữ liệu công khai:** Ngoài test tự động, tự đọc trực tiếp raw JSON trả về từ các endpoint công khai để chắc chắn không lọt email hoặc cancel token.
- **An toàn của luồng hủy chỗ:** Tự xác nhận request `GET` vào cancel link tuyệt đối không làm thay đổi trạng thái DB, và trong DB chỉ lưu mã băm SHA-256 của token (đồng thời `email_outbox.payload` được xóa sạch sau khi gửi email).