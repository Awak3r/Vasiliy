#include "wake_clip.h"
#include <cassert>
int main() {
    WakeClip clip;
    int16_t block[512] = {};
    auto feed = [&](int n, bool speech, int value) {
        std::fill_n(block, 512, value);
        int hits = 0;
        while(n--) {
            if (clip.Feed(block,512,speech)) {
                ++hits;
                assert(clip.Size() >= 3200 && clip.Size() <= WakeClip::kMax);
                assert(clip.Data()[0] != 777);
                clip.Reset();
            }
        }
        return hits;
    };
    assert(!feed(40,false,777));
    assert(!feed(8,false,0));
    assert(!feed(1,true,500));
    assert(!feed(12,false,0));
    assert(!feed(24,true,400));
    assert(!feed(3,false,0));
    assert(!feed(4,true,300));
    assert(feed(10,false,0)==1);
    assert(!feed(75,true,400));
    assert(feed(6,false,0)==1);
    assert(!feed(130,true,400));
    assert(!feed(10,false,0));
    assert(!feed(15,true,700));
    clip.Reset();
    assert(!feed(10,false,0));
    assert(!feed(12,true,300));
    assert(feed(9,false,0)==1);
    // AFE can delay VAD until the start of the word is in its cache.
    // The rolling fetch history has a different signal here by construction.
    clip.Reset();
    assert(!feed(8, false, 777));
    int16_t onset[2 * WakeClip::kBlock];
    std::fill_n(onset, WakeClip::kBlock, 111);
    std::fill_n(onset + WakeClip::kBlock, WakeClip::kBlock, 222);
    std::fill_n(block, WakeClip::kBlock, 333);
    assert(!clip.Feed(block, WakeClip::kBlock, true, onset, 2 * WakeClip::kBlock));
    // Ignore a second cache during the same utterance; never append it twice.
    assert(!clip.Feed(block, WakeClip::kBlock, true, onset, 2 * WakeClip::kBlock));
    for (int i = 0; i < 3; ++i) assert(!clip.Feed(block, WakeClip::kBlock, true));
    std::fill_n(block, WakeClip::kBlock, 0);
    for (int i = 0; i < 5; ++i) assert(!clip.Feed(block, WakeClip::kBlock, false));
    assert(clip.Feed(block, WakeClip::kBlock, false));
    assert(clip.Size() == 13 * WakeClip::kBlock);
    assert(clip.Data()[0] == 111 && clip.Data()[WakeClip::kBlock] == 222);
    assert(clip.Data()[2 * WakeClip::kBlock] == 333);
    clip.Reset();
    int16_t oversized[7 * WakeClip::kBlock]{};
    std::fill_n(oversized, 2 * WakeClip::kBlock, 777);
    std::fill_n(oversized + 2 * WakeClip::kBlock, WakeClip::kPreroll, 123);
    assert(!clip.Feed(block, WakeClip::kBlock, true, oversized, 7 * WakeClip::kBlock));
    assert(!feed(4, true, 600));
    assert(feed(6, false, 0) == 1);

}
