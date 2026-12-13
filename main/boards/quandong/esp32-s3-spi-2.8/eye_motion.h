#pragma once

#include <algorithm>
#include <array>
#include <cstddef>
#include <cstdint>
#include <cmath>
#include <string_view>
#include <utility>

namespace eye_motion {
// gaze x/y, left/right opening, bend, right offset, inward slope, lid cut, bounce
using Pose = std::array<float, 9>;

inline constexpr Pose kNeutral{0, 0, 1, 1, 0, 0, 0, 0, 0};

inline Pose Expression(std::string_view name) {
    if (name == "joy" || name == "funny") name = "happy";
    if (name == "shocked") name = "surprised";
    static constexpr std::pair<std::string_view, Pose> poses[] = {
        {"neutral", {0, 0, 1, 1, 0, 0, 0, 0, 0}},
        {"happy", {0, -4, 0.56f, 0.56f, 1, 0, 0, 0, 0}},
        {"surprised", {0, -5, 1.27f, 1.27f, 0, 0, 0, 0, 0}},
        {"thinking", {10, -2, 0.54f, 1.05f, 0, -5, 0, 0, 0}},
        {"sleepy", {0, 11, 0.34f, 0.29f, 0, 0, 0, 0, 0}},
        {"sad", {0, 13, 0.62f, 0.62f, -0.38f, 0, -0.28f, 0.22f, 0}},
        {"angry", {0, -1, 0.87f, 0.87f, 0, 0, 0.18f, 0.94f, 0}},
        {"skeptical", {-11, 3, 0.31f, 0.91f, 0, -10, 0.09f, 0.32f, 0}},
        {"proud", {0, -10, 0.65f, 0.65f, 0.48f, 0, -0.06f, 0.05f, 0}},
        {"wink", {5, 0, 0.94f, 0.13f, 0.12f, 3, 0, 0, 0}},
        {"worried", {0, -3, 1.02f, 1.02f, 0, 0, -0.18f, -0.61f, 0}},
        {"embarrassed", {-19, 15, 0.46f, 0.52f, -0.28f, 5, 0, 0, 0}},
        {"excited", {0, -8, 0.93f, 0.93f, 0.85f, 0, 0, 0, 6}},
        {"serious", {0, 0, 0.73f, 0.73f, 0, 0, 0, 0.51f, 0}},
        {"curious", {13, -9, 1.21f, 0.83f, 0, 11, 0, 0, 0}},
        {"confused", {-6, 8, 0.74f, 0.42f, -0.21f, -16, -0.12f, 0.12f, 0}},
        {"laughing", {0, 2, 0.43f, 0.43f, 1, 0, 0, 0, 5}},
        {"relaxed", {0, 6, 0.39f, 0.39f, -0.77f, 0, 0, 0, 0}},
    };
    for (const auto& entry : poses) if (entry.first == name) return entry.second;
    return kNeutral;
}

// Signed coordinates: mirror slope and lid on the right eye.
inline std::pair<float, float> Column(float x, float h, float bend, float slope, float lid) {
    const float r = std::min(h, 29.f);
    const float corner = std::max(0.f, std::abs(x) - 32.5f + r);
    const float edge = h - r + std::sqrt(std::max(0.f, r*r - corner*corner));
    const float u = x / 32.5f;
    const float mid = h * (bend * (1.47f*u*u - .92f) + slope*u);
    const float span = edge * (1 - .53f * std::abs(bend));
    const float cut = h * (-.88f + std::abs(lid)*.96f + lid*u*.77f);
    return {lid == 0 ? mid-span : std::clamp(cut, mid-span, mid+span), mid+span};
}

inline float Ease(float t) {
    t = std::clamp(t, 0.0f, 1.0f);
    return t * t * (3 - 2 * t);
}

struct Transition {
    Pose from = kNeutral;
    Pose to = kNeutral;
    uint32_t started = 0;
    uint32_t duration = 1;

    Pose At(uint32_t now) const {
        const float blend = Ease(static_cast<float>(now - started) / duration);
        Pose result{};
        for (std::size_t i = 0; i < result.size(); ++i) result[i] = from[i] + (to[i] - from[i]) * blend;
        return result;
    }

    void Retarget(Pose target, uint32_t now, uint32_t ms) {
        if (target == to) return;
        from = At(now);
        to = target;
        started = now;
        duration = ms;
    }
};
}