#pragma once
#include <algorithm>
#include <cmath>
#include <cstdint>
#include "vasya_weights.h"

// Mono 16 kHz. Only the AFE processing task touches this fixed-size workspace.
class VasyaDetector {
public:
    struct Metrics {
        unsigned blocks = 0, short_count = 0, long_count = 0, weak = 0, evaluated = 0;
        int peak = 0, threshold = 0, margin = -9999;
    };
    const Metrics& Stats() const { return metrics_; }
    void ClearStats() { metrics_ = {}; }
    void Reset() { used_ = frames_ = quiet_ = 0; peak_ = 0; }
    bool Feed(const int16_t* pcm, int count) {
        for (int i = 0; i < count; ++i) {
            // Block the microphone DC bias and low-frequency rumble before gating.
            float sample = pcm[i] - dc_;
            dc_ += sample * .025f;
            real_[used_++] = sample;
            if (used_ == 256) {
                used_ = 0;
                if (Frame()) return true;
            }
        }
        return false;
    }
private:
    static constexpr int kMaxFrames = 96;
    static constexpr int kEndQuietFrames = 12;
    Metrics metrics_;
    int used_ = 0, frames_ = 0, quiet_ = 0;
    float floor_[128] = {};
    unsigned cursor_ = 0;
    float peak_ = 0, dc_ = 0;
    float power_[kMaxFrames];
    float real_[256], imag_[256], bands_[kMaxFrames][24];
    float input_[32][24], hidden_[15][24], output_[6][24];

    bool Frame() {
        float energy = 0;
        for (float v : real_) energy += v * v;
        energy /= 256;
        peak_ = std::max(peak_, energy);
        // Track the quietest 16 ms over the last two seconds, even in a long
        // noisy segment. Do not let speech immediately raise its own threshold.
        floor_[cursor_++ % 128] = energy;
        float noise = *std::min_element(floor_, floor_ + 128);
        float gate = std::max(noise * 4.f, 9.f * 9.f);
        ++metrics_.blocks;
        metrics_.peak = std::max(metrics_.peak, static_cast<int>(sqrtf(energy)));
        metrics_.threshold = static_cast<int>(sqrtf(gate));
        if (energy < std::max(gate, peak_ * .003f)) {
            if (!frames_) {peak_ = 0; return false;}
            if (++quiet_ >= kEndQuietFrames) {
                int length = frames_ - quiet_ + 1;
                bool hit = false;
                if (length < 12) ++metrics_.short_count;
                else if (length > kMaxFrames) ++metrics_.long_count;
                else if (peak_ < std::max(35.f * 35.f, noise * 12.f)) ++metrics_.weak;
                else {
                    ++metrics_.evaluated;
                    hit = Predict(0, length, noise);
                    // A nearby click can extend the segment by several silent frames.
                    // Retry only when a clear gap separates a weak edge from speech.
                    if (!hit && length >= 20) {
                        int first = 0, last = length;
                        const float edge = std::max(noise * 18.f, peak_ * .012f);
                        while (first < length && power_[first] < edge) ++first;
                        while (last > first && power_[last - 1] < edge) --last;
                        if (first < 5 || first > 18) first = 0;
                        if (length - last < 5 || length - last > 18) last = length;
                        if ((first || last != length) && last - first >= 12) {
                            hit = Predict(first, last - first, noise, true);
                        }
                    }
                }
                Reset();
                return hit;
            }
        } else quiet_ = 0;
        if (frames_ < kMaxFrames) {
            power_[frames_] = energy;
            Spectrum(bands_[frames_]);
        }
        // Keep enough overflow to distinguish 96 voiced frames from 97
        // even after subtracting the quiet frames at the end.
        if (frames_ < kMaxFrames + kEndQuietFrames) ++frames_;
        return false;
    }
    void Spectrum(float* dst) {
        using namespace vasya_weights;
        for (int i = 0; i < 256; ++i) {real_[i] *= window[i]; imag_[i] = 0;}
        for (int i=1,j=0; i<256; ++i) {
            int bit=128;
            for (; j&bit; bit>>=1) j^=bit;
            j ^= bit;
            if (i<j) std::swap(real_[i],real_[j]);
        }
        for (int h=1; h<256; h*=2) {
            for (int i=0; i<256; i+=2*h) for (int k=0; k<h; ++k) {
                int a=i+k,b=a+h,t=k*(128/h);
                float r=real_[b]*cosine[t]-imag_[b]*sine[t];
                float v=imag_[b]*cosine[t]+real_[b]*sine[t];
                real_[b]=real_[a]-r;imag_[b]=imag_[a]-v;
                real_[a]+=r;imag_[a]+=v;
            }
        }
        for (int j=0;j<24;++j) {
            float p=1e-8f;
            for(int k=edges[j];k<edges[j+1];++k) p+=real_[k]*real_[k]+imag_[k]*imag_[k];
            dst[j]=logf(p);
        }
    }
    static void Layer(const float x[][24],float y[][24],int n,const float* weights,const float* bias) {
        for(int i=0;i<n;++i) for(int j=0;j<24;++j) {
            const float* w=weights+j*72;
            float a=bias[j],b=a;
            for(int k=0;k<24;++k) for(int u=0;u<3;++u) {
                a+=x[2*i+u][k]*(*w);b+=x[2*i+u+1][k]*(*w++);
            }
            y[i][j]=std::max(0.f,std::max(a,b));
        }
    }
    bool Predict(int first, int n, float noise, bool trimmed = false) {
        using namespace vasya_weights;
        float top=-100;
        for(int i=0;i<n;++i) for(float v:bands_[first+i]) top=std::max(top,v);
        for(int i=0;i<32;++i) {
            int at=first+(i*(n-1)+15)/31;
            float sum=0;
            for(int k=0;k<24;++k){input_[i][k]=std::max(top-14.f,bands_[at][k]);sum+=input_[i][k];}
            for(float& v:input_[i]) v=(v-sum/24.f)*.25f;
        }
        Layer(input_,hidden_,15,w1,b1);Layer(hidden_,output_,6,w2,b2);
        float reject=0,best=-1e9f;
        for(int j=0;j<6;++j) {
            float score=b3[j];
            for(int k=0;k<24;++k) for(int i=0;i<6;++i) score+=output_[i][k]*w3[j*144+k*6+i];
            if (!j) reject=score;else best=std::max(best,score);
        }
        metrics_.margin = std::max(metrics_.margin, static_cast<int>((best - reject) * 10.f));
        const bool clear = peak_ > std::max(180.f * 180.f, 64.f * noise);
        return best - reject > (trimmed ? 3.5f : (clear ? 2.4f : 3.f));
    }
};
