#ifndef INTERCOM_H
#define INTERCOM_H

#include <string>
#include <string_view>

namespace intercom {

inline constexpr std::string_view kFxVoice = "wss://vasiliy-awak3r.fxtun.ru/voice/ws";

inline constexpr char kFxBootstrap[] = "https://vasiliy-awak3r.fxtun.ru/voice/bootstrap";
inline bool FxFirmware(std::string_view url) {
    constexpr std::string_view prefix = "https://vasiliy-awak3r.fxtun.ru/voice/firmware/";
    return url.size() == prefix.size() + 48 && url.substr(0, prefix.size()) == prefix &&
           url.substr(prefix.size()).find_first_not_of("0123456789abcdef") == std::string_view::npos;
}

inline std::string VoiceUrl(std::string_view stored, int version) {
    if ((version == 0 || version == 1) && stored == "wss://ota.awak3r.ru/voice/ws") {
        return std::string(kFxVoice);
    }
    return std::string(stored);
}

// Wake checks only use our FX origin, including classic legacy provisioning.
inline const char* WakeUrl(std::string_view stored, int version) {
    if ((version != 0 && version != 1) || VoiceUrl(stored, version) != kFxVoice) return nullptr;
    return "https://vasiliy-awak3r.fxtun.ru/voice/wake";
}

inline std::string InboxUrl(std::string_view websocket_url, int protocol_version) {
    // The classic protocol is configured with either an explicit 1 or the default (0).
    // Refuse alternate origins, URLs with credentials/queries and newer wire formats.
    if ((protocol_version != 0 && protocol_version != 1) ||
        (websocket_url != "wss://ota.awak3r.ru/voice/ws" && websocket_url != kFxVoice)) {
        return {};
    }
    return "https" + std::string(websocket_url.substr(3)) + "?inbox=1";
}

inline std::string Authorization(std::string_view token) {
    constexpr std::string_view prefix = "Bearer ";
    if (token.substr(0, prefix.size()) == prefix) token.remove_prefix(prefix.size());
    if (token.empty()) return {};
    for (unsigned char ch : token) {
        if (ch <= ' ' || ch >= 127) return {};
    }
    return std::string(prefix) + std::string(token);
}

enum class Inbox { Ready, Empty, Unauthorized, Unavailable };

inline Inbox PollStatus(int status) {
    switch (status) {
        case 200: return Inbox::Ready;
        case 204: return Inbox::Empty;
        case 401: return Inbox::Unauthorized;
        default: return Inbox::Unavailable;
    }
}

// Used separately on the receive task (wire gating) and main task (playback
// lifecycle). A disconnect never discards audio already accepted.
class Receive {
public:
    void Begin() {
        phase_ = Phase::Waiting;
        peer_closed_ = false;
        had_speech_ = false;
    }
    bool Start() {
        if (phase_ != Phase::Waiting) return false;
        phase_ = Phase::Playing;
        had_speech_ = true;
        return true;
    }
    void Stop() {
        if (phase_ == Phase::Playing) phase_ = Phase::Complete;
    }
    void Disconnect() {
        peer_closed_ = true;
        if (phase_ != Phase::Complete) phase_ = Phase::Interrupted;
    }
    bool Complete() const { return phase_ == Phase::Complete; }
    bool AcceptsAudio() const { return phase_ == Phase::Playing; }
    bool HadSpeech() const { return had_speech_; }
    bool CanFinish(bool playback_idle, bool close_grace_expired = false) const {
        return playback_idle && (peer_closed_ || (Complete() && close_grace_expired));
    }

private:
    enum class Phase { Inactive, Waiting, Playing, Complete, Interrupted };
    Phase phase_ = Phase::Inactive;
    bool peer_closed_ = false;
    bool had_speech_ = false;
};

}  // namespace intercom

#endif