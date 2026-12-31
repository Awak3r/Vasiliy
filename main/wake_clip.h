#pragma once
#include <algorithm>
#include <cstdint>

// AFE provides mono 16 kHz, 512 samples per fetch on the 2.8 inch S3.
// A long utterance is discarded in its entirety, never sliced into requests.
class WakeClip {
public:
    static constexpr int kBlock = 512;
    static constexpr int kMax = 100 * kBlock;
    static constexpr int kPreroll = 5 * kBlock;
    void Reset() {
        std::fill_n(pcm_, size_, 0);
        size_ = voiced_ = quiet_ = 0;
        discard_ = false;
    }
    bool Feed(const int16_t* data, int count, bool speech,
              const int16_t* onset = nullptr, int onset_count = 0) {
        if (!data || count != kBlock) { Reset(); return false; }
        if (discard_) {
            if (speech) quiet_ = 0;
            else if (++quiet_ >= 6) Reset();
            return false;
        }
        // The AFE supplies samples preceding the first VAD speech frame.
        // Replace, rather than duplicate, the history and retain the same cap.
        if (speech && !voiced_ && onset && onset_count > 0) {
            Reset();
            size_ = std::min(onset_count, kPreroll);
            std::copy_n(onset + (onset_count - size_), size_, pcm_);
        }
        if (!voiced_ && !speech && size_ == kPreroll) {
            std::copy_n(pcm_ + kBlock, 4 * kBlock, pcm_);
            size_ -= kBlock;
        }
        if (size_ + count > kMax) {
            Reset();
            discard_ = true;
            return false;
        }
        std::copy_n(data, count, pcm_ + size_);
        size_ += count;
        if (speech) { ++voiced_; quiet_ = 0; }
        else if (voiced_ && ++quiet_ >= 6) {
            if (voiced_ >= 5) return true;
            Reset();
        }
        return false;
    }
    int Size() const { return size_; }
    const int16_t* Data() const { return pcm_; }
private:
    int size_ = 0, voiced_ = 0, quiet_ = 0;
    bool discard_ = false;
    int16_t pcm_[kMax];
};
