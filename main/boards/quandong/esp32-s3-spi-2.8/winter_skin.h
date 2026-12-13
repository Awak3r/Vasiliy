#pragma once
#include <algorithm>
#include <cmath>
#include <cstdint>

namespace winter {
constexpr int kFlakes = 20;
struct Point { int x, y; };
struct Placement { int x, y, pom_x, pom_y; };

inline Placement Hat(float gaze, float top, uint32_t frame) {
    const int x = std::clamp(110 + int(std::lround(.48f * gaze)), 95, 124);
    const int y = std::clamp(int(std::lround(top)) - 5, 68, 140);
    const int swing = int(std::lround(3 * std::sin(frame * .24f)));
    return {x - 84, y - 64, x - 94, y - 25 + swing};
}

inline Point Snow(int i, uint32_t frame) {
    const int y = ((frame * (7 + i % 5 * 3) / 12 + i * 83) % 220);
    const int drift = int(6 * std::sin(frame * .063f + i));
    int x = (i % 2 ? 301 : 17) + (i * 13 % 21) - 10 + drift;
    if (y < 50 && i % 3 == 0) x = 180 + i * 6 + drift;
    if (y > 195 && i % 3 == 1) x = 48 + i * 11 + drift;
    return {x, y};
}
}  // namespace winter