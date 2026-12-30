#pragma once
#include "wake_decision.h"
#include <algorithm>
#include <array>
#include <atomic>
#include <cstdint>
#include <charconv>
#include <mutex>
#include <string_view>
#include <string>

namespace wake_diag {
// No audio, text, levels, identifiers, or per-frame events. Lifetime is one boot.
enum Stage { Candidate, Request, Hit, Miss, Error, HitApplied, HitDropped, DroppedEpoch, DroppedExpired, DroppedState, DroppedPlayback, Count };
inline std::array<std::atomic<uint32_t>, Count> counters{};
inline void Note(Stage s) { counters[s].fetch_add(1, std::memory_order_relaxed); }
inline std::atomic<uint32_t> last_drop_age_ms{};
inline void Drop(wake_decision::DropReason reason, int64_t age_us) {
    using wake_decision::DropReason;
    switch (reason) {
        case DropReason::None: return;
        case DropReason::Epoch: Note(DroppedEpoch); break;
        case DropReason::Expired: Note(DroppedExpired); break;
        case DropReason::State: Note(DroppedState); break;
        case DropReason::Playback: Note(DroppedPlayback); break;
    }
    last_drop_age_ms.store(static_cast<uint32_t>(std::clamp<int64_t>(age_us / 1000, 0, UINT32_MAX)),
                           std::memory_order_relaxed);
    Note(HitDropped);
}
struct ServiceTiming { uint32_t asr_ms{}, gate_ms{}; };
inline ServiceTiming ParseServiceTiming(std::string_view header) {
    const auto sep = header.find(',');
    if (header.empty() || header.size() > 12 || sep == header.npos) return {};
    ServiceTiming s;
    auto parse = [](std::string_view field, uint32_t& v) {
        const auto result = std::from_chars(field.data(), field.data() + field.size(), v);
        return result.ec == std::errc{} && result.ptr == field.data() + field.size();
    };
    if (!parse(header.substr(0, sep), s.asr_ms) || !parse(header.substr(sep + 1), s.gate_ms) ||
        s.asr_ms > s.gate_ms || s.gate_ms > 30000) return {};
    return s;
}
inline uint32_t Millis(int64_t us) {
    return static_cast<uint32_t>(std::clamp<int64_t>(us / 1000, 0, UINT32_MAX));
}
struct HitTiming {
    uint32_t prep_ms{}, open_ms{}, headers_ms{}, body_auth_ms{}, dispatch_ms{}, asr_ms{}, gate_ms{};
    bool via_standby{};
};
inline std::mutex timing_mutex;
inline bool timing_valid{};
inline HitTiming last_timing{};
inline void RecordTiming(HitTiming timing) {
    std::lock_guard lock(timing_mutex);
    last_timing = timing;
    timing_valid = true;
}
inline std::string Watch() {
    std::string msg = "watch d1";
    for (const auto& counter : counters) {
        msg += ' ';
        msg += std::to_string(counter.load(std::memory_order_relaxed));
    }
    msg += ' ';
    msg += std::to_string(last_drop_age_ms.load(std::memory_order_relaxed));
    std::array<uint32_t, 9> values;
    {
        std::lock_guard lock(timing_mutex);
        values = {timing_valid, last_timing.prep_ms, last_timing.open_ms, last_timing.headers_ms,
                  last_timing.body_auth_ms, last_timing.dispatch_ms, last_timing.asr_ms, last_timing.gate_ms, last_timing.via_standby};
    }
    for (auto v : values) {
        msg += ' ';
        msg += std::to_string(v);
    }
    return msg;
}
}
