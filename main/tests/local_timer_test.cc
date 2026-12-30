#include "local_timer.h"

#include <cassert>
#include <cstdio>

namespace {
using namespace local_timer;

bool Receive(Timer& timer, const std::string& message, int64_t now) {
    auto* root = cJSON_Parse(message.c_str());
    const auto command = ParseCommand(root, message);
    cJSON_Delete(root);
    if (command) timer.Apply(*command, now);
    return command.has_value();
}
}

int main() {
    Timer timer;
    constexpr int64_t start = (int64_t{1} << 32) * 1000;
    assert(Receive(timer, R"({"type":"timer","action":"start","seconds":6,"label":"Чай"})", start));
    assert(timer.View().phase == Phase::Running);
    assert(timer.View().label == "Чай");
    assert(timer.View().SecondsLeft(start) == 6);
    assert(timer.View().SecondsLeft(start + kSecondUs - 1) == 6);
    assert(timer.View().SecondsLeft(start + kSecondUs) == 5);
    const auto end = start + 6 * kSecondUs;
    assert(!timer.Poll(end - 1, true));
    assert(!timer.Poll(end, false)); // Still speaking at expiry; no dependency on a socket.
    assert(timer.View().phase == Phase::Pending);
    assert(!timer.Poll(end + 10 * kSecondUs, false));
    const auto idle = end + 11 * kSecondUs;
    assert(timer.Poll(idle, true));
    assert(timer.View().phase == Phase::Alert);
    assert(!timer.Poll(idle + kAlertUs - 1, true));
    assert(timer.View().phase == Phase::Alert);
    assert(!timer.Poll(idle + kAlertUs, true));
    assert(timer.View().phase == Phase::Off);

    assert(Receive(timer, R"({"type":"timer","action":"start","seconds":86400,"label":""})", start));
    assert(timer.View().SecondsLeft(start) == kMaxSeconds);
    assert(timer.View().SecondsLeft(start + kSecondUs) == kMaxSeconds - 1);
    const auto original_deadline = timer.View().until_us;
    const char* invalid[] = {
        R"({"type":"timer","action":"start","seconds":0,"label":""})",
        R"({"type":"timer","action":"start","seconds":86401,"label":""})",
        R"({"type":"timer","action":"start","seconds":2.5,"label":""})",
        R"({"type":"timer","action":"start","seconds":1e999,"label":""})",
        R"({"type":"timer","action":"start","seconds":"1","label":""})",
        R"({"type":"timer","action":"start","seconds":1})",
        R"({"type":"timer","action":"start","seconds":1,"label":null})",
        R"({"type":"timer","action":"start","seconds":1,"label":"x\u0000y"})",
        R"({"type":"timer","action":"cancel\u0000not-cancel"})",
        R"({"type":"timer","action":"stop"})",
    };
    for (const auto* message : invalid) {
        assert(!Receive(timer, message, start + kSecondUs));
        assert(timer.View().until_us == original_deadline);
    }
    const std::string prefix = R"({"type":"timer","action":"start","seconds":1,"label":")";
    const std::string suffix = R"("})";
    std::string label;
    for (int i = 0; i < 48; ++i) label += "я";
    assert(label.size() == kMaxLabelBytes);
    assert(!Receive(timer, prefix + label + "a" + suffix, start));
    assert(!Receive(timer, prefix + "\xf0\x80\x80\x80" + suffix, start));
    assert(!Receive(timer, prefix + "\xed\xa0\x80" + suffix, start));
    assert(Receive(timer, prefix + label + suffix, start + 3 * kSecondUs));
    assert(timer.View().label == label);
    assert(timer.View().until_us == start + 4 * kSecondUs);
    assert(!timer.Poll(timer.View().until_us, false));
    assert(timer.View().phase == Phase::Pending);
    assert(Receive(timer, R"({"type":"timer","action":"cancel"})", start + 5 * kSecondUs));
    assert(timer.View().phase == Phase::Off);
    assert(!timer.Poll(start + 6 * kSecondUs, true));
    assert(Receive(timer, prefix + R"(literal \\u0000)" + suffix, start));
    assert(timer.View().label == "literal \\u0000");
    assert(timer.Poll(start + kSecondUs, true));
    assert(timer.View().label == "literal \\u0000");
    assert(!timer.Poll(start + 2 * kSecondUs, true)); // Don't enqueue the alert twice.
    assert(Receive(timer, prefix + "replacement" + suffix, start + 2 * kSecondUs));
    assert(timer.View().phase == Phase::Running);
    assert(timer.View().label == "replacement");
    std::puts("local timer countdown, validation, idle expiry, cancellation and replacement passed");
}