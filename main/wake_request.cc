#include "application.h"
#include "board.h"
#include "intercom.h"
#include "protocols/websocket_protocol.h"
#include "settings.h"
#include "wake_clip.h"
#include "wake_decision.h"
#include "wake_diag.h"
#include <esp_log.h>
#include <esp_random.h>
#include <psa/crypto.h>
#include <mbedtls/platform_util.h>
#include <cstring>
#include <ctime>
#include <new>

#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_USE_AFE_WAKE_WORD && CONFIG_USE_AUDIO_PROCESSOR && CONFIG_LOG_MAXIMUM_LEVEL <= 3
namespace {
struct Job {
    uint32_t epoch;
    int64_t start;
    int bytes;
    uint8_t pcm[WakeClip::kMax * 2];
    ~Job() { mbedtls_platform_zeroize(pcm, bytes); }
};

// Import a volatile, direction-specific key. Only the local NVS and Infinix
// have the original device token. The scoped relay bearer is not a key.
struct Key {
    mbedtls_svc_key_id_t id{};
    ~Key() { if (valid) psa_destroy_key(id); }
    bool valid = false;
    bool Load(const char* scope, const std::string& secret, psa_key_usage_t usage) {
        std::string input = scope + secret;
        uint8_t material[32];
        size_t size = 0;
        auto rc = psa_hash_compute(PSA_ALG_SHA_256, reinterpret_cast<const uint8_t*>(input.data()),
                                   input.size(), material, sizeof(material), &size);
        mbedtls_platform_zeroize(input.data(), input.size());
        psa_key_attributes_t a = PSA_KEY_ATTRIBUTES_INIT;
        psa_set_key_type(&a, PSA_KEY_TYPE_AES);
        psa_set_key_bits(&a, 256);
        psa_set_key_algorithm(&a, PSA_ALG_GCM);
        psa_set_key_usage_flags(&a, usage);
        valid = rc == PSA_SUCCESS && size == sizeof(material) &&
                psa_import_key(&a, material, size, &id) == PSA_SUCCESS;
        psa_reset_key_attributes(&a);
        mbedtls_platform_zeroize(material, sizeof(material));
        return valid;
    }
};

using wake_decision::Result;

template <class Hit>
Result Check(Job& job, const std::atomic<uint32_t>& epoch, Hit on_hit) {
    Settings ws("websocket", false);
    const auto* url = intercom::WakeUrl(ws.GetString("url"), ws.GetInt("version"));
    if (!url) {
        ESP_LOGW("Wake", "unsupported voice configuration");
        return Result::Error;
    }
    auto secret = ws.GetString("token");
    if (secret.starts_with("Bearer ")) secret.erase(0, 7);
    Key in, out;
    bool ready = secret.size() >= 32 && psa_crypto_init() == PSA_SUCCESS &&
                 in.Load("vasiliy-wake-in-v1:", secret, PSA_KEY_USAGE_ENCRYPT) &&
                 out.Load("vasiliy-wake-out-v1:", secret, PSA_KEY_USAGE_DECRYPT);
    if (!secret.empty()) mbedtls_platform_zeroize(secret.data(), secret.size());
    if (!ready) return Result::Error;
    uint8_t header[20];
    esp_fill_random(header, 12);
    const uint64_t stamp = time(nullptr);
    memcpy(header + 12, &stamp, 8);  // ESP32-S3 is little endian.
    std::string body(reinterpret_cast<const char*>(header), sizeof(header));
    body.resize(sizeof(header) + job.bytes + 16);
    size_t written = 0;
    auto rc = psa_aead_encrypt(in.id, PSA_ALG_GCM, header, 12, header, sizeof(header), job.pcm,
                               job.bytes, reinterpret_cast<uint8_t*>(body.data()) + sizeof(header),
                               job.bytes + 16, &written);
    mbedtls_platform_zeroize(job.pcm, job.bytes);
    if (rc != PSA_SUCCESS || written != body.size() - sizeof(header)) return Result::Error;
    if (epoch.load() != job.epoch) return Result::Error;
    auto* network = Board::GetInstance().GetNetwork();
    decltype(network->CreateHttp()) http;
    uint8_t reply[29];
    size_t got = 0;
    int status = -1;
    std::string ws_reply;
    wake_diag::ServiceTiming service;
    auto before_open = esp_timer_get_time();
    auto after_open = before_open;
    auto after_headers = before_open;
    wake_diag::Note(wake_diag::Request);
    // The existing standby bridge only accepts up to two seconds.
    const bool standby = job.bytes <= 2 * 16000 * 2 &&
                         WebsocketProtocol::CheckWakeStandby(body, ws_reply, after_open);
    if (standby) {
        after_headers = esp_timer_get_time();
        if (ws_reply.size() >= 3 + sizeof(reply) && ws_reply.starts_with("WA1")) {
            memcpy(reply, ws_reply.data() + 3, sizeof(reply));
            got = sizeof(reply);
            status = 200;
            service = wake_diag::ParseServiceTiming(std::string_view(ws_reply).substr(3 + sizeof(reply)));
        }
    } else {
        if (epoch.load() != job.epoch) return Result::Error;
        http = network->CreateHttp();
        if (!http) return Result::Error;
        http->SetTimeout(3500);
        http->SetHeader("Content-Type", "application/octet-stream");
        http->SetContent(std::move(body));
        before_open = esp_timer_get_time();
        if (!http->Open("POST", url)) {
            ESP_LOGW("Wake", "HTTPS request failed");
            return Result::Error;
        }
        after_open = esp_timer_get_time();
        status = http->GetStatusCode().value_or(-1);
        after_headers = esp_timer_get_time();
        if (status == 200) {
            while (got < sizeof(reply)) {
                auto n = http->Read(reinterpret_cast<char*>(reply + got), sizeof(reply) - got);
                if (!n || *n <= 0) break;
                got += *n;
            }
        }
    }
    auto action = wake_decision::Action::Miss;
    return wake_decision::Finish([&]() {
        if (got != sizeof(reply)) {
            ESP_LOGW("Wake", "status=%d bytes=%u", status, static_cast<unsigned>(got));
            return Result::Error;
        }
        uint8_t decision[17]{};
        if (psa_aead_decrypt(out.id, PSA_ALG_GCM, reply, 12, header, sizeof(header), reply + 12, 17,
                             decision, sizeof(decision), &written) != PSA_SUCCESS || written != 1 || !wake_decision::KnownAction(decision[0])) {
            ESP_LOGW("Wake", "decision authentication failed");
            return Result::Error;
        }
        action = static_cast<wake_decision::Action>(decision[0]);
        return action == wake_decision::Action::Miss ? Result::Miss : Result::Hit;
    }, [&]() { if (http) http->Close(); }, [&]() {
        const auto verified = esp_timer_get_time();
        // Relay timing is diagnostic only; the verdict still requires authentication.
        if (http) service = wake_diag::ParseServiceTiming(http->GetResponseHeader("X-Voice-Wake-Timing"));
        const wake_diag::HitTiming timing{wake_diag::Millis(before_open - job.start),
            wake_diag::Millis(after_open - before_open), wake_diag::Millis(after_headers - after_open),
            wake_diag::Millis(verified - after_headers), 0, service.asr_ms, service.gate_ms, standby};
        on_hit(timing, verified, action);
    });
}
}  // namespace

bool Application::CanCaptureWake() {
    return GetDeviceState() == kDeviceStateIdle && !wake_pending_.load() &&
           intercom_id_.load() == 0 && audio_service_.IsPlaybackIdle();
}

void Application::QueueWakeCheck(const int16_t* pcm, int count) {
    wake_diag::Note(wake_diag::Candidate);
    const auto epoch = wake_epoch_.load();
    if (!pcm || count < 3200 || count > WakeClip::kMax || !CanCaptureWake() ||
        wake_pending_.exchange(true)) return;
    auto* job = new (std::nothrow) Job;
    if (!job) { wake_pending_ = false; return; }
    job->epoch = epoch;
    job->start = esp_timer_get_time();
    job->bytes = count * 2;
    memcpy(job->pcm, pcm, job->bytes);
    Schedule([this, job]() {
        if (job->epoch != wake_epoch_ || !CanReceiveIntercom() || !audio_service_.IsPlaybackIdle() ||
            esp_timer_get_time() - job->start > 500000) {
            delete job;
            wake_pending_ = false;
            return;
        }
        if (xTaskCreate([](void* arg) {
                auto& app = Application::GetInstance();
                auto* work = static_cast<Job*>(arg);
                const auto epoch = work->epoch;
                const auto started = work->start;
                auto result = Check(*work, app.wake_epoch_, [&app, epoch, started](wake_diag::HitTiming timing, int64_t verified, wake_decision::Action action) {
                    wake_diag::Note(wake_diag::Hit);
                    app.Schedule([&app, epoch, started, timing, verified, action]() mutable {
                        const auto now = esp_timer_get_time();
                        const auto age = now - started;
                        timing.dispatch_ms = wake_diag::Millis(now - verified);
                        wake_diag::RecordTiming(timing);
                        const bool current = epoch == app.wake_epoch_;
                        const bool ready = current && age <= wake_decision::kFreshUs && app.CanReceiveIntercom();
                        const auto reason = wake_decision::RejectHit(current, age, ready,
                            ready && app.audio_service_.IsPlaybackIdle());
                        if (reason != wake_decision::DropReason::None) {
                            wake_diag::Drop(reason, age);
                            ESP_LOGI("Wake", "hit not applied reason=%d ms=%ld", int(reason), long(age / 1000));
                            return;
                        }
                        wake_diag::Note(wake_diag::HitApplied);
                        ESP_LOGI("Wake", "hit applied ms=%ld", long(age / 1000));
                        if (action == wake_decision::Action::OneMinuteTimer) {
                            if (wake_decision::CanStartTimer(app.local_timer_.View().phase == local_timer::Phase::Off)) {
                                app.local_timer_.Apply(local_timer::Command{60, {}}, now);
                                app.PublishLocalTimer();
                            }
                            return;  // A complete command does not open the microphone again.
                        }
                        app.play_popup_on_listening_ = true;
                        app.HandleToggleChatEvent();
                    });
                });
                if (result == Result::Miss) wake_diag::Note(wake_diag::Miss);
                if (result == Result::Error) wake_diag::Note(wake_diag::Error);
                delete work;
                app.wake_pending_ = false;
                ESP_LOGI("Wake", "check closed result=%d ms=%ld", int(result),
                         long((esp_timer_get_time() - started) / 1000));
                vTaskDelete(nullptr);
            }, "wake_check", 8192, job, 2, nullptr) != pdPASS) {
            delete job;
            wake_pending_ = false;
        }
    });
}
#endif
