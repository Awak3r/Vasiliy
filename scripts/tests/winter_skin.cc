#include "winter_skin.h"
#include <cassert>
#include <iostream>
int main() {
    for (int frame = 0; frame < 1200; ++frame) {
        for (int i = 0; i < winter::kFlakes; ++i) {
            auto f = winter::Snow(i, frame);
            assert(f.x >= 0 && f.x <= 318 && f.y >= 0 && f.y < 220);
            assert(f.x < 40 || f.x > 278 || f.y > 195 || (f.x > 165 && f.y < 50));
        }
        auto hat = winter::Hat(frame % 90 - 45, frame % 120 + 40, frame);
        assert(hat.x >= 0 && hat.x + 136 <= 320 && hat.y >= 0 && hat.y + 84 <= 160);
        assert(hat.pom_x >= 0 && hat.pom_y >= 0);
    }
    std::cout << "Winter layout OK\n";
}