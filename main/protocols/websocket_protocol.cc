#include "websocket_protocol.h"
#include "voice_standby.h"
#include "wake_diag.h"
#include <esp_timer.h>
#include <atomic>
#include <new>
#include "application.h"
#include "board.h"
#include "display.h"
#include "settings.h"
#include "system_info.h"

#include <esp_log.h>
#include <arpa/inet.h>
#include <cJSON.h>
#include <cstring>
#include <http.h>
#include "assets/lang_config.h"

#include <psa/crypto.h>

namespace {
std::string VoiceEndpoint(const std::string& stored, int version) {
#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
    return intercom::VoiceUrl(stored, version);
#else
    return stored;
#endif
}

// The TLS terminator must never receive the original bootstrap credential.
std::string VoiceCredential(const std::string& endpoint, const std::string& token) {
    if (endpoint != intercom::kFxVoice) return token;
    auto auth = intercom::Authorization(token);
    if (auth.empty() || psa_crypto_init() != PSA_SUCCESS) return {};
    auto input = "vasiliy-fx-v1:" + auth.substr(7);
    uint8_t digest[32];
    size_t size = 0;
    if (psa_hash_compute(PSA_ALG_SHA_256, reinterpret_cast<const uint8_t*>(input.data()),
                         input.size(), digest, sizeof(digest), &size) != PSA_SUCCESS ||
        size != sizeof(digest)) return {};
    constexpr char hex[] = "0123456789abcdef";
    std::string scoped = "Bearer ";
    for (auto byte : digest) {
        scoped += hex[byte >> 4];
        scoped += hex[byte & 15];
    }
    return scoped;
}

void EnablePong(const std::shared_ptr<WebSocket>& socket) {
    // Defer writes out of the transport callback (the modem's AT event task).
    std::weak_ptr<WebSocket> weak = socket;
    socket->OnPing([weak](const char* data, size_t len) {
        Application::GetInstance().Schedule([weak, payload = std::string(data, len)]() {
            if (auto ws = weak.lock()) ws->SendPong(payload.data(), payload.size());
        });
    });
}

struct ParkedVoice {
    std::shared_ptr<WebSocket> socket;
    std::shared_ptr<StandbyDispatch> route;
    std::string auth;
    int64_t checked = 0;
    uint64_t ota_offer = 0;
    int64_t ota_expires = 0;
};
std::mutex park_mutex;
ParkedVoice parked;
unsigned park_epoch = 0;
int64_t park_after = 0;
constexpr int64_t kParkedLifetimeUs = 14'000'000;

// Move ownership out before calling transport code; TLS shutdown joins a task.
ParkedVoice TakeParked(const std::string& auth) {
    ParkedVoice link;
    {
        std::lock_guard lock(park_mutex);
        ++park_epoch;
        link = std::exchange(parked, {});
    }
    if (link.socket && link.socket->IsConnected() && link.auth == auth &&
        esp_timer_get_time() - link.checked < kParkedLifetimeUs) return link;
    return {};
}

#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
uint64_t ota_sequence = 0;
// Stay well inside the server's retry window even if TLS stalls.
constexpr int64_t kOtaOfferLifetimeUs = 5'000'000;

intercom::Inbox PollParked(const std::string& endpoint, const std::string& auth, uint64_t& ota_offer) {
    ParkedVoice link;
    unsigned epoch;
    {
        std::lock_guard lock(park_mutex);
        if (esp_timer_get_time() < park_after) return intercom::Inbox::Unavailable;
        epoch = park_epoch;
        link = std::exchange(parked, {});
    }
    auto failed = [epoch]() {
        std::lock_guard lock(park_mutex);
        if (epoch == park_epoch) park_after = esp_timer_get_time() + 60'000'000;
        return intercom::Inbox::Unavailable;
    };
    if (!link.socket || !link.socket->IsConnected() || link.auth != auth) {
        link = {};
        link.socket = Board::GetInstance().GetNetwork()->CreateWebSocket(2);
        if (!link.socket) return failed();
        link.auth = auth;
        auto route = link.route = std::make_shared<StandbyDispatch>(
            [] { Application::GetInstance().NotifyIntercomHint(); });
        auto& ws = *link.socket;
        ws.SetHeader("Authorization", auth.c_str());
        ws.SetHeader("Protocol-Version", "1");
        ws.SetHeader("Device-Id", SystemInfo::GetMacAddress().c_str());
        ws.SetHeader("Client-Id", Board::GetInstance().GetUuid().c_str());
        ws.SetHeader("X-Voice-Standby", "1");
        ws.SetHeader("X-Voice-Wake-Diag", "1");
        ws.SetHeader("X-Voice-Wake-Link", "1");
        ws.SetHeader("X-Voice-Ota", "2");
        ws.OnData([route](const char* p, size_t n, bool binary) { route->Receive(p, n, binary); });
        ws.OnDisconnected([route]() { route->Disconnect(); });
        EnablePong(link.socket);
        if (!ws.Connect(endpoint.c_str())) return failed();
    }
    const auto watch = link.route->HasWakeDiagnostics() ? wake_diag::Watch() : std::string("watch");
    const auto watch_started = esp_timer_get_time();
    if (!link.route->Begin() || !link.socket->Send(watch)) return failed();
    auto result = link.route->Wait();
    if (result == intercom::Inbox::Unavailable) return failed();
    link.checked = esp_timer_get_time();
    {
        std::lock_guard lock(park_mutex);
        if (epoch == park_epoch && !parked.socket) {
            link.ota_offer = 0;
            link.ota_expires = watch_started + kOtaOfferLifetimeUs;
            if (link.checked < link.ota_expires && link.route->HasOtaOffer()) {
                if (++ota_sequence == 0) ++ota_sequence;
                link.ota_offer = ota_sequence;
            }
            parked = std::move(link);
            // Return a ticket only for the specific response just re-parked.
            ota_offer = parked.ota_offer;
        }
    }
    return result;
}
#endif
}  // namespace

void WebsocketProtocol::DropStandby() { (void)TakeParked({}); }

bool WebsocketProtocol::AckStandbyOta(uint64_t offer, std::function<bool()> can_write,
                                     std::function<void(int64_t)> done) {
#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
    // Sending and TLS teardown may block. Claim on the main loop, then write
    // off-loop with exclusive ownership of the exact parked link.
    struct AckJob {
        ParkedVoice link;
        unsigned epoch;
        std::function<bool()> can_write;
        std::function<void(int64_t)> done;
    };
    auto job = std::unique_ptr<AckJob>(new (std::nothrow) AckJob{{}, 0, std::move(can_write), std::move(done)});
    if (!job) return false;
    {
        std::lock_guard lock(park_mutex);
        if (!offer || parked.ota_offer != offer || !parked.socket ||
            esp_timer_get_time() >= parked.ota_expires ||
            !parked.route->HasOtaOffer()) return false;
        job->epoch = ++park_epoch;
        job->link = std::exchange(parked, {});
    }
    auto* arg = job.release();
    if (xTaskCreate([](void* data) {
            {
                std::unique_ptr<AckJob> work(static_cast<AckJob*>(data));
                const auto& link = work->link;
                const auto current = [&] {
                    std::lock_guard lock(park_mutex);
                    return work->epoch == park_epoch && esp_timer_get_time() < link.ota_expires;
                };
                const auto live = [&] { return link.route->HasOtaOffer() && link.socket->IsConnected(); };
                const bool sent = work->can_write() && current() && live() &&
                                  link.socket->Send("ota-ack") && current() && live();
                work->done(sent ? link.ota_expires : 0);
            }
            vTaskDelete(nullptr);
        }, "ota_ack", 4096, arg, 2, nullptr) == pdPASS) return true;
    // No writer was started. Return the connection without the OTA ticket.
    job.reset(arg);
    job->link.ota_offer = 0;
    {
        std::lock_guard lock(park_mutex);
        if (job->epoch == park_epoch && !parked.socket) parked = std::move(job->link);
    }
#endif
    return false;
}

bool WebsocketProtocol::CheckWakeStandby(std::string& sealed, std::string& reply, int64_t& sent_at) {
#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
    ParkedVoice link;
    unsigned epoch;
    {
        std::lock_guard lock(park_mutex);
        if (!parked.socket || esp_timer_get_time() - parked.checked >= kParkedLifetimeUs) return false;
        epoch = park_epoch;
        link = std::exchange(parked, {});
        link.ota_offer = 0;  // A wake borrower supersedes the OTA offer.
    }
    auto park = [&] {
        std::lock_guard lock(park_mutex);
        if (epoch == park_epoch && !parked.socket) parked = std::move(link);
    };
    if (!link.socket->IsConnected()) return false;
    if (!link.route->BeginWake()) { park(); return false; }
    sealed.insert(0, "WQ1");
    const bool sent = link.socket->Send(sealed.data(), sealed.size(), true);
    sent_at = esp_timer_get_time();
    if (sent) reply = link.route->WaitWake();
    if (!reply.empty()) {
        link.checked = esp_timer_get_time();
        park();
    }
    return true;
#else
    return false;
#endif
}

#define TAG "WS"

WebsocketProtocol::WebsocketProtocol() { event_group_handle_ = xEventGroupCreate(); }

WebsocketProtocol::~WebsocketProtocol() {
    CloseAudioChannel();
    vEventGroupDelete(event_group_handle_);
}

bool WebsocketProtocol::Start() {
    // Only connect to server when audio channel is needed
    return true;
}

bool WebsocketProtocol::SendAudio(std::unique_ptr<AudioStreamPacket> packet) {
    if (receive_only_ || websocket_ == nullptr || !websocket_->IsConnected()) {
        return false;
    }

    if (version_ == 2) {
        std::string serialized;
        serialized.resize(sizeof(BinaryProtocol2) + packet->payload.size());
        auto bp2 = (BinaryProtocol2*)serialized.data();
        bp2->version = htons(version_);
        bp2->type = 0;
        bp2->reserved = 0;
        bp2->timestamp = htonl(packet->timestamp);
        bp2->payload_size = htonl(packet->payload.size());
        memcpy(bp2->payload, packet->payload.data(), packet->payload.size());

        return websocket_->Send(serialized.data(), serialized.size(), true);
    } else if (version_ == 3) {
        std::string serialized;
        serialized.resize(sizeof(BinaryProtocol3) + packet->payload.size());
        auto bp3 = (BinaryProtocol3*)serialized.data();
        bp3->type = 0;
        bp3->reserved = 0;
        bp3->payload_size = htons(packet->payload.size());
        memcpy(bp3->payload, packet->payload.data(), packet->payload.size());

        return websocket_->Send(serialized.data(), serialized.size(), true);
    } else {
        return websocket_->Send(packet->payload.data(), packet->payload.size(), true);
    }
}

bool WebsocketProtocol::SendText(const std::string& text) {
    // Intercom writes only the hello and receive command, never chat/MCP control.
    if (receive_only_ || websocket_ == nullptr || !websocket_->IsConnected()) {
        return false;
    }

    if (!websocket_->Send(text)) {
        ESP_LOGE(TAG, "Failed to send text: %s", text.c_str());
        SetError(Lang::Strings::SERVER_ERROR);
        return false;
    }

    return true;
}

bool WebsocketProtocol::IsAudioChannelOpened() const {
    return HasLiveAudioChannel() && !error_occurred_ && !IsTimeout();
}

bool WebsocketProtocol::HasLiveAudioChannel() const {
    return websocket_ != nullptr && websocket_->IsConnected();
}

void WebsocketProtocol::CloseAudioChannel(bool send_goodbye) {
    (void)send_goodbye;  // Websocket doesn't need to send goodbye message
    websocket_.reset();
    receive_only_ = false;
}

bool WebsocketProtocol::OpenAudioChannel() {
    return OpenChannel(false);
}

bool WebsocketProtocol::SupportsIntercom() const {
#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
    // The transport can dump request headers at DEBUG. Never enable credentialed
    // inbox polling in a profile that compiles those messages in.
    Settings settings("websocket", false);
    return !intercom::InboxUrl(settings.GetString("url"), settings.GetInt("version")).empty() &&
           !intercom::Authorization(settings.GetString("token")).empty();
#else
    return false;
#endif
}

intercom::Inbox WebsocketProtocol::PollIntercomInbox(uint64_t& ota_offer) {
    ota_offer = 0;
    Settings settings("websocket", false);
    int version = settings.GetInt("version");
    auto endpoint = VoiceEndpoint(settings.GetString("url"), version);
    auto url = intercom::InboxUrl(endpoint, version);
    auto auth = intercom::Authorization(VoiceCredential(endpoint, settings.GetString("token")));
    if (url.empty() || auth.empty()) return intercom::Inbox::Unavailable;

#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
    if (endpoint == intercom::kFxVoice) {
        auto result = PollParked(endpoint, auth, ota_offer);
        if (result != intercom::Inbox::Unavailable) return result;
    }
#endif
    // Same network stack/certificate bundle as WSS, and no redirect following.
    auto http = Board::GetInstance().GetNetwork()->CreateHttp();
    if (!http) return intercom::Inbox::Unavailable;
    http->SetTimeout(3000);
    http->SetHeader("Authorization", auth);
    http->SetHeader("Device-Id", SystemInfo::GetMacAddress());
    http->SetHeader("Protocol-Version", "1");
    if (!http->Open("GET", url)) return intercom::Inbox::Unavailable;
    auto status = http->GetStatusCode();
    http->Close();
    return intercom::PollStatus(status.value_or(-1));
}

bool WebsocketProtocol::OpenIntercomChannel() {
    return SupportsIntercom() && OpenChannel(true);
}

bool WebsocketProtocol::OpenChannel(bool receive_only, bool use_parked) {
    Settings settings("websocket", false);
    std::string url = settings.GetString("url");
    std::string token = settings.GetString("token");
    int version = settings.GetInt("version");
    url = VoiceEndpoint(url, version);
    token = VoiceCredential(url, token);
    if (url == intercom::kFxVoice && token.empty()) return false;
    if (receive_only) {
        token = intercom::Authorization(token);
        if (token.empty() || intercom::InboxUrl(url, version).empty()) return false;
    }
    CloseAudioChannel();
    receive_only_ = receive_only;
    version_ = version == 0 ? 1 : version;
    xEventGroupClearBits(event_group_handle_, WEBSOCKET_PROTOCOL_SERVER_HELLO_EVENT | WEBSOCKET_PROTOCOL_STANDBY_LOST_EVENT);

    error_occurred_ = false;

    auto network = Board::GetInstance().GetNetwork();
    auto warm = use_parked && url == intercom::kFxVoice && version_ == 1 ? TakeParked(token) : ParkedVoice{};
    websocket_ = warm.socket;
    if (!websocket_) websocket_ = network->CreateWebSocket(1);
    if (websocket_ == nullptr) {
        ESP_LOGE(TAG, "Failed to create websocket");
        return false;
    }

    if (!warm.socket) {
        if (!token.empty()) {
            // If token not has a space, add "Bearer " prefix
            if (token.find(" ") == std::string::npos) {
                token = "Bearer " + token;
            }
            websocket_->SetHeader("Authorization", token.c_str());
        }
        websocket_->SetHeader("Protocol-Version", std::to_string(version_).c_str());
        websocket_->SetHeader("Device-Id", SystemInfo::GetMacAddress().c_str());
        websocket_->SetHeader("Client-Id", Board::GetInstance().GetUuid().c_str());
    }
    const bool timer_enabled = !token.empty() && Board::GetInstance().GetDisplay()->SupportsLocalTimer();
    intercom::Receive stream;
    stream.Begin();
    auto data_handler = [this, timer_enabled, receive_only, stream](const char* data, size_t len, bool binary) mutable {
        if (binary) {
            if (receive_only && !stream.AcceptsAudio()) return;
            if (on_incoming_audio_ != nullptr) {
                if (version_ == 2) {
                    BinaryProtocol2* bp2 = (BinaryProtocol2*)data;
                    bp2->version = ntohs(bp2->version);
                    bp2->type = ntohs(bp2->type);
                    bp2->timestamp = ntohl(bp2->timestamp);
                    bp2->payload_size = ntohl(bp2->payload_size);
                    auto payload = (uint8_t*)bp2->payload;
                    on_incoming_audio_(std::make_unique<AudioStreamPacket>(AudioStreamPacket{
                        .sample_rate = server_sample_rate_,
                        .frame_duration = server_frame_duration_,
                        .timestamp = bp2->timestamp,
                        .payload = std::vector<uint8_t>(payload, payload + bp2->payload_size)}));
                } else if (version_ == 3) {
                    BinaryProtocol3* bp3 = (BinaryProtocol3*)data;
                    bp3->type = bp3->type;
                    bp3->payload_size = ntohs(bp3->payload_size);
                    auto payload = (uint8_t*)bp3->payload;
                    on_incoming_audio_(std::make_unique<AudioStreamPacket>(AudioStreamPacket{
                        .sample_rate = server_sample_rate_,
                        .frame_duration = server_frame_duration_,
                        .timestamp = 0,
                        .payload = std::vector<uint8_t>(payload, payload + bp3->payload_size)}));
                } else {
                    on_incoming_audio_(std::make_unique<AudioStreamPacket>(AudioStreamPacket{
                        .sample_rate = server_sample_rate_,
                        .frame_duration = server_frame_duration_,
                        .timestamp = 0,
                        .payload = std::vector<uint8_t>((uint8_t*)data, (uint8_t*)data + len)}));
                }
            }
        } else {
            // Parse JSON data
            const char* parsed_end = nullptr;
            auto root = cJSON_ParseWithLengthOpts(data, len, &parsed_end, false);
            auto type = cJSON_GetObjectItem(root, "type");
            if (cJSON_IsString(type)) {
                if (strcmp(type->valuestring, "hello") == 0) {
                    ParseServerHello(root);
                } else if (receive_only) {
                    // Wire-level gating keeps the first Opus frame even if it
                    // arrives before the main task handles tts.start.
                    if (strcmp(type->valuestring, "tts") == 0) {
                        auto state = cJSON_GetObjectItem(root, "state");
                        bool forward = false;
                        if (cJSON_IsString(state)) {
                            if (strcmp(state->valuestring, "start") == 0) {
                                forward = stream.Start();
                            } else if (strcmp(state->valuestring, "stop") == 0) {
                                forward = stream.AcceptsAudio();
                                stream.Stop();
                            } else if (strcmp(state->valuestring, "sentence_start") == 0) {
                                forward = stream.AcceptsAudio();
                            }
                        }
                        if (forward && on_incoming_json_) on_incoming_json_(root);
                    } else if (stream.AcceptsAudio() && strcmp(type->valuestring, "llm") == 0 && on_incoming_json_) {
                        on_incoming_json_(root);
                    }
                } else if (strcmp(type->valuestring, "timer") == 0) {
                    // This command is accepted only on the credentialed WS that advertises it.
                    if (timer_enabled && parsed_end &&
                        std::string_view(parsed_end, data + len - parsed_end).find_first_not_of(" \t\r\n") ==
                            std::string_view::npos) {
                        Application::GetInstance().ReceiveLocalTimer(root, {data, len});
                    }
                } else {
                    if (on_incoming_json_ != nullptr) {
                        on_incoming_json_(root);
                    }
                }
            } else if (!receive_only) {
                ESP_LOGE(TAG, "Missing message type, data: %s", std::string(data, len).c_str());
            }
            cJSON_Delete(root);
        }
        last_incoming_time_ = std::chrono::steady_clock::now();
    };
    auto promoted = warm.socket ? std::make_shared<std::atomic_bool>(false) : nullptr;
    auto disconnected = [this, promoted]() {
        if (promoted && !promoted->load()) {
            xEventGroupSetBits(event_group_handle_, WEBSOCKET_PROTOCOL_STANDBY_LOST_EVENT);
            return;
        }
        ESP_LOGI(TAG, "Websocket disconnected");
        if (on_audio_channel_closed_) on_audio_channel_closed_();
    };
    if (warm.socket) {
        if (!warm.route->Activate(std::move(data_handler), std::move(disconnected))) {
            websocket_.reset();
            warm = {};
            return OpenChannel(receive_only, false);
        }
        ESP_LOGI(TAG, "Standby transport reused");
    } else {
        websocket_->OnData(std::move(data_handler));

        EnablePong(websocket_);

        websocket_->OnDisconnected(std::move(disconnected));

        ESP_LOGI(TAG, "Connecting to websocket server (protocol %d)", version_);
        if (auto connected = websocket_->Connect(url.c_str()); !connected) {
            ESP_LOGE(TAG, "Failed to connect to websocket server");
            if (!receive_only) SetError(Lang::Strings::SERVER_NOT_CONNECTED);
            return false;
        }
    }
    // Send hello message to describe the client
    auto message = GetHelloMessage(timer_enabled, receive_only);
    auto retry_cold = [&]() {
        websocket_.reset();
        warm = {};
        return OpenChannel(receive_only, false);
    };
    if (!(warm.socket || receive_only ? websocket_->Send(message) : SendText(message))) {
        return warm.socket ? retry_cold() : false;
    }

    // Wait for server hello
    EventBits_t bits =
        xEventGroupWaitBits(event_group_handle_, WEBSOCKET_PROTOCOL_SERVER_HELLO_EVENT | WEBSOCKET_PROTOCOL_STANDBY_LOST_EVENT, pdTRUE,
                            pdFALSE, pdMS_TO_TICKS(warm.socket ? 2400 : (receive_only ? 3000 : 10000)));
    if (warm.socket && (!(bits & WEBSOCKET_PROTOCOL_SERVER_HELLO_EVENT) ||
                        (bits & WEBSOCKET_PROTOCOL_STANDBY_LOST_EVENT))) {
        ESP_LOGW(TAG, "Standby handshake failed, connecting again");
        return retry_cold();
    }
    if (!(bits & WEBSOCKET_PROTOCOL_SERVER_HELLO_EVENT)) {
        ESP_LOGE(TAG, "Failed to receive server hello");
        if (!receive_only) SetError(Lang::Strings::SERVER_TIMEOUT);
        return false;
    }

    if (promoted) {
        if (!websocket_->IsConnected()) return retry_cold();
        promoted->store(true);
    }
    if (on_audio_channel_opened_ != nullptr) {
        on_audio_channel_opened_();
    }

    return !receive_only || websocket_->Send(R"({"type":"intercom","state":"receive"})");
}

std::string WebsocketProtocol::GetHelloMessage(bool timer_enabled, bool intercom_enabled) {
    // keys: message type, version, audio_params (format, sample_rate, channels)
    cJSON* root = cJSON_CreateObject();
    cJSON_AddStringToObject(root, "type", "hello");
    cJSON_AddNumberToObject(root, "version", version_);
    AddClientCapabilities(root);
    if (intercom_enabled) {
        auto* features = cJSON_GetObjectItemCaseSensitive(root, "features");
        cJSON_AddBoolToObject(features, "intercom", true);
    }
    if (timer_enabled) {
        auto* features = cJSON_GetObjectItemCaseSensitive(root, "features");
        cJSON_AddBoolToObject(features, "timer", true);
        cJSON_AddNumberToObject(root, "timer_remaining", Application::GetInstance().LocalTimerRemaining());
    }
    cJSON_AddStringToObject(root, "transport", "websocket");
    cJSON* audio_params = cJSON_CreateObject();
    cJSON_AddStringToObject(audio_params, "format", "opus");
    cJSON_AddNumberToObject(audio_params, "sample_rate", 16000);
    cJSON_AddNumberToObject(audio_params, "channels", 1);
    cJSON_AddNumberToObject(audio_params, "frame_duration", OPUS_FRAME_DURATION_MS);
    cJSON_AddItemToObject(root, "audio_params", audio_params);
    auto json_str = cJSON_PrintUnformatted(root);
    std::string message(json_str);
    cJSON_free(json_str);
    cJSON_Delete(root);
    return message;
}

void WebsocketProtocol::ParseServerHello(const cJSON* root) {
    auto transport = cJSON_GetObjectItem(root, "transport");
    if (!cJSON_IsString(transport)) {
        ESP_LOGE(TAG, "Missing or non-string transport in server hello");
        return;
    }
    if (strcmp(transport->valuestring, "websocket") != 0) {
        ESP_LOGE(TAG, "Unsupported transport: %s", transport->valuestring);
        return;
    }

    auto session_id = cJSON_GetObjectItem(root, "session_id");
    if (cJSON_IsString(session_id)) {
        session_id_ = session_id->valuestring;
        ESP_LOGI(TAG, "Session ID: %s", session_id_.c_str());
    }

    auto audio_params = cJSON_GetObjectItem(root, "audio_params");
    if (cJSON_IsObject(audio_params)) {
        auto sample_rate = cJSON_GetObjectItem(audio_params, "sample_rate");
        if (cJSON_IsNumber(sample_rate)) {
            server_sample_rate_ = sample_rate->valueint;
        }
        auto frame_duration = cJSON_GetObjectItem(audio_params, "frame_duration");
        if (cJSON_IsNumber(frame_duration)) {
            server_frame_duration_ = frame_duration->valueint;
        }
    }

    xEventGroupSetBits(event_group_handle_, WEBSOCKET_PROTOCOL_SERVER_HELLO_EVENT);
}
