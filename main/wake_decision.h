#pragma once
#include <cstdint>

namespace wake_decision {
enum class Result { Error, Miss, Hit };
// The authenticated reply carries a fixed action, not executable text.
enum class Action : uint8_t { Miss = 0, Listen = 1, OneMinuteTimer = 2 };
constexpr bool KnownAction(uint8_t raw) { return raw <= static_cast<uint8_t>(Action::OneMinuteTimer); }
constexpr bool CanStartTimer(bool timer_off) { return timer_off; }
enum class DropReason { None, Epoch, Expired, State, Playback };
inline constexpr int64_t kFreshUs = 4'500'000;

// Keep the original guard's priority when multiple conditions are true.
constexpr DropReason RejectHit(bool current, int64_t age_us, bool ready, bool playback_idle) {
    if (!current) return DropReason::Epoch;
    if (age_us > kFreshUs) return DropReason::Expired;
    if (!ready) return DropReason::State;
    if (!playback_idle) return DropReason::Playback;
    return DropReason::None;
}

// Only the authenticated verdict can open the microphone. Publish a hit before
// closing the HTTP transport, because TLS teardown can wait on its reader.
// The caller still owns the job until close completes.
template <class Decode, class Close, class Hit>
Result Finish(Decode decode, Close close, Hit hit) {
    const auto result = decode();
    if (result == Result::Hit) hit();
    close();
    return result;
}
}  // namespace wake_decision
