#include "local_timer.h"

#include <algorithm>
#include <cstring>

namespace local_timer {
namespace {

// cJSON decodes U+0000 into a NUL in a C string and does not expose its length.
// Refuse this escape in timer frames instead of accepting a truncated value.
bool ContainsNul(std::string_view wire) {
    for (size_t i = 0; i < wire.size(); ++i) {
        if (wire[i] == '\0') return true;
        if (wire[i] != '\\') continue;
        if (wire.substr(i, 6) == "\\u0000") return true;
        if (i + 1 < wire.size() && wire[i + 1] == '\\') ++i;
    }
    return false;
}

bool ValidLabel(std::string_view label) {
    for (size_t i = 0; i < label.size();) {
        const auto lead = static_cast<uint8_t>(label[i++]);
        if (lead < 0x20 || lead == 0x7f) return false;
        if (lead < 0x80) continue;
        if (lead < 0xc2 || lead > 0xf4) return false;
        const int tail = lead <= 0xdf ? 1 : lead <= 0xef ? 2 : 3;
        if (label.size() - i < static_cast<size_t>(tail)) return false;
        const auto next = static_cast<uint8_t>(label[i]);
        if ((lead == 0xe0 && next < 0xa0) || (lead == 0xed && next > 0x9f) ||
            (lead == 0xf0 && next < 0x90) || (lead == 0xf4 && next > 0x8f)) return false;
        for (int j = 0; j < tail; ++j) {
            if ((static_cast<uint8_t>(label[i++]) & 0xc0) != 0x80) return false;
        }
    }
    return true;
}

bool IsString(const cJSON* item, const char* text) {
    return cJSON_IsString(item) && std::strcmp(item->valuestring, text) == 0;
}
} // namespace

std::optional<Command> ParseCommand(const cJSON* root, std::string_view wire) {
    if (!IsString(cJSON_GetObjectItemCaseSensitive(root, "type"), "timer") || ContainsNul(wire)) {
        return std::nullopt;
    }
    const auto* action = cJSON_GetObjectItemCaseSensitive(root, "action");
    if (IsString(action, "cancel")) return Command{};
    if (!IsString(action, "start")) return std::nullopt;

    const auto* seconds = cJSON_GetObjectItemCaseSensitive(root, "seconds");
    const auto* label = cJSON_GetObjectItemCaseSensitive(root, "label");
    if (!cJSON_IsNumber(seconds) || !cJSON_IsString(label)) return std::nullopt;
    const double n = seconds->valuedouble;
    if (!(n >= 1 && n <= kMaxSeconds) || n != static_cast<int>(n)) return std::nullopt;
    const size_t len = strnlen(label->valuestring, kMaxLabelBytes + 1);
    const std::string_view text(label->valuestring, len);
    if (len > kMaxLabelBytes || !ValidLabel(text)) return std::nullopt;
    return Command{static_cast<int>(n), std::string(text)};
}

int64_t Snapshot::RemainingUs(int64_t now) const {
    return phase == Phase::Running ? std::clamp(until_us - now, int64_t{0}, duration_us) : 0;
}

int Snapshot::SecondsLeft(int64_t now) const {
    return static_cast<int>((RemainingUs(now) + kSecondUs - 1) / kSecondUs);
}

void Timer::Apply(const Command& command, int64_t received_at) {
    if (command.seconds == 0) {
        view_ = {};
        return;
    }
    const auto duration = command.seconds * kSecondUs;
    view_ = {Phase::Running, received_at + duration, duration, command.label};
}

bool Timer::Poll(int64_t now, bool can_alert) {
    if (view_.phase == Phase::Running && now >= view_.until_us) view_.phase = Phase::Pending;
    if (view_.phase == Phase::Pending && can_alert) {
        view_.phase = Phase::Alert;
        view_.until_us = now + kAlertUs;
        return true;
    }
    if (view_.phase == Phase::Alert && now >= view_.until_us) view_ = {};
    return false;
}

} // namespace local_timer