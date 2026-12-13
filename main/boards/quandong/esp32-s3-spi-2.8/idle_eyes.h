#pragma once
#include "eye_motion.h"

namespace eye_motion {
inline Pose AfterReply(Pose pose, uint32_t age) {
    if (age >= 5000) return kNeutral;
    const float fade = Ease((static_cast<float>(age) - 2000) / 3000);
    for (size_t i=0; i<pose.size(); ++i) pose[i] += (kNeutral[i]-pose[i])*fade;
    return pose;
}

class IdleEyes {
    struct Stage {
        uint32_t start;
        uint8_t brightness;
        float opening, range;
        uint32_t delay, jitter;
    };
    static constexpr Stage stages[] = {
        {0, 100, 1, 17, 1100, 1200}, {30000, 100, .96f, 13, 2000, 1700},
        {120000, 86, .84f, 9, 3500, 2500}, {300000, 66, .63f, 6, 3000, 2000},
        {600000, 23, .31f, 0, 0, 0}
    };
    static unsigned Phase(uint32_t age) {
        unsigned n=0;
        while (n<4 && age>=stages[n+1].start) ++n;
        return n;
    }
    uint32_t seed_=1, next_look_=350, next_blink_=2500, next_nod_=301500;
    uint32_t blink_=0, nod_=0, last_=0;
    float x_=0, y_=0, dx_=0, dy_=0;
    bool doubled_=false;
    uint32_t Random(uint32_t range) {
        seed_ ^= seed_ << 13;
        seed_ ^= seed_ >> 17;
        seed_ ^= seed_ << 5;
        return seed_ % range;
    }
public:
    void Reset(uint32_t seed) {
        *this = IdleEyes{};
        seed_=seed ? seed : 1;
        next_blink_=2000+Random(2000);
        next_nod_=301000+Random(1000);
    }
    static uint8_t Brightness(uint32_t age) { return stages[Phase(age)].brightness; }
    Pose At(uint32_t age) {
        const auto i=Phase(age);
        const auto& stage=stages[i];
        auto p=kNeutral;
        p[2]=p[3]=stage.opening;
        if (i==4) {
            p[1]=12+1.6f*std::sin((age % 4189)*.0015f);
            p[4]=-.9f;
            return p;
        }
        if (age>=next_look_) {
            dx_=Random(10)<3 ? 0 : (Random(2001)*.001f-1)*stage.range;
            dy_=(Random(2001)*.001f-1)*stage.range*.38f;
            next_look_=age+stage.delay+Random(stage.jitter);
        }
        const float blend=1-std::exp(-static_cast<float>(age-last_)/155);
        last_=age;
        x_+=(dx_-x_)*blend;
        y_+=(dy_-y_)*blend;
        p[0]=x_;
        p[1]=y_+2*i+1.6f*std::sin(age*.0016f);
        if (i==3) {
            if (age>=next_nod_) { nod_=age; next_nod_=age+3000+Random(2000); }
            if (age-nod_<1800) {
                float dip=std::sin(3.14159265f*(age-nod_)/1800);
                dip*=dip;
                p[1]+=8*dip;
                p[2]=p[3]=stage.opening-.44f*dip;
                p[4]=-.35f*dip;
            }
        }
        if (age>=next_blink_) {
            blink_=age;
            doubled_=!doubled_ && Random(100)<13;
            next_blink_=age+(doubled_ ? 320 : 2400+Random(3100));
        }
        if (blink_ && age-blink_<170) {
            p[2]=p[3]=p[2]*(1-.92f*std::sin(3.14159265f*(age-blink_)/170));
        }
        return p;
    }
};
} // namespace eye_motion