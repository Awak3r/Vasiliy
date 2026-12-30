#pragma once

#include <cstdint>
#include <optional>
#include <string>
#include <string_view>

#include <cJSON.h>

namespace local_timer {

constexpr int64_t kSecondUs = 1000000;
constexpr int64_t kAlertUs = 4400000;
constexpr int kMaxSeconds = 86400;
constexpr size_t kMaxLabelBytes = 96;

struct Command {
    int seconds = 0; // Zero represents explicit cancellation only.
    std::string label;
};

std::optional<Command> ParseCommand(const cJSON* root, std::string_view wire);

enum class Phase { Off, Running, Pending, Alert };

struct Snapshot {
    Phase phase = Phase::Off;
    int64_t until_us = 0;
    int64_t duration_us = 0;
    std::string label;

    int64_t RemainingUs(int64_t now) const;
    int SecondsLeft(int64_t now) const;
};

// App task owns this state; display receives copies and draws from the same clock.
class Timer {
public:
    void Apply(const Command& command, int64_t received_at);
    bool Poll(int64_t now, bool can_alert); // True exactly when the local cue should play.
    const Snapshot& View() const { return view_; }

private:
    Snapshot view_;
};

} // namespace local_timer