#include "vasya_detector.h"

#include <cassert>
#include <cstdio>

int main() {
    for (const int voiced : {85, 86, 96, 97, 180}) {
        VasyaDetector detector;
        int16_t block[256] = {};
        for (int i = 0; i < 16; ++i) detector.Feed(block, 256);
        for (int i = 0; i < 256; ++i) block[i] = (i & 8) ? 2500 : -2500;
        for (int i = 0; i < voiced; ++i) detector.Feed(block, 256);
        std::fill_n(block, 256, 0);
        for (int i = 0; i < 20; ++i) detector.Feed(block, 256);
        const auto stats = detector.Stats();
        std::printf("voiced=%d evaluated=%u long=%u\n", voiced, stats.evaluated, stats.long_count);
        assert(stats.evaluated == (voiced <= 96 ? 1u : 0u));
        assert(stats.long_count == (voiced > 96 ? 1u : 0u));
    }
}
