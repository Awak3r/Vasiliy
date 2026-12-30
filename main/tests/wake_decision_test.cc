#include "wake_decision.h"
#include <cassert>
#include <vector>
using namespace wake_decision;

int main() {
    static_assert(RejectHit(false, 0, true, true) == DropReason::Epoch);
    static_assert(RejectHit(true, 4500001, true, true) == DropReason::Expired);
    static_assert(RejectHit(true, 4500000, true, true) == DropReason::None);
    static_assert(RejectHit(true, 1, false, false) == DropReason::State);
    static_assert(RejectHit(true, 1, true, false) == DropReason::Playback);

    for (auto expected : {Result::Hit, Result::Miss, Result::Error}) {
        std::vector<char> order;
        int calls = 0;
        const auto status = Finish(
            [&]() { order.push_back('A'); return expected; },
            [&]() { order.push_back('C'); },
            [&]() { order.push_back('H'); ++calls; });
        assert(status == expected);
        assert(calls == (expected == Result::Hit ? 1 : 0));
        if (expected == Result::Hit) assert((order == std::vector<char>{'A', 'H', 'C'}));
        else assert((order == std::vector<char>{'A', 'C'}));
    }
}
