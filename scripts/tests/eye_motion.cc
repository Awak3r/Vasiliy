#include "eye_motion.h"
#include <cassert>
#include <cmath>
#include <iostream>
#include <string>
#include <vector>

int main() {
    using namespace eye_motion;
    std::vector<Pose> poses;
    std::string name;
    while (std::cin >> name) {
        auto pose = Expression(name);
        for (float value : pose) {
            float expected;
            assert(std::cin >> expected);
            assert(std::abs(expected - value) < 0.0001f);
        }
        for (auto previous : poses) assert(previous != pose);
        poses.push_back(pose);
    }
    assert(poses.size() == 18 && Expression("unknown") == kNeutral);
    for (auto a : poses) for (auto b : poses) {
        Transition t;
        t.Retarget(a, 0, 410);
        t.Retarget(b, 500, 410);
        for (unsigned ms = 0; ms <= 410; ms += 10) {
            auto p = t.At(500 + ms);
            for (int eye : {0, 1}) for (int x = -32; x <= 32; ++x) {
                auto h = std::min(57.5f, 41 * p[2 + eye]);
                auto [top, bottom] = Column(x, h, p[4], eye ? -p[6] : p[6], eye ? -p[7] : p[7]);
                assert(top <= bottom && top >= -60 && bottom <= 59);
            }
        }
    }
    std::cout << poses.size() << " poses, " << poses.size()*poses.size() << " transitions OK\n";
}