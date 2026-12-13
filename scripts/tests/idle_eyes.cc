#include "idle_eyes.h"
#include <cassert>
#include <iostream>
using namespace eye_motion;
int main() {
    IdleEyes eyes;
    eyes.Reset(123);
    assert(eyes.Brightness(29999)==100 && eyes.Brightness(30000)==100);
    assert(eyes.Brightness(119999)==100 && eyes.Brightness(120000)==86);
    assert(eyes.Brightness(299999)==86 && eyes.Brightness(300000)==66);
    assert(eyes.Brightness(599999)==66 && eyes.Brightness(600000)==23);
    bool blink=false, gaze=false, doze=false;
    for (unsigned t=0; t<1800000; t+=16) {
        auto p=eyes.At(t);
        for(float v:p) assert(std::isfinite(v));
        assert(std::abs(p[0])<=17 && p[2]>0 && p[2]<=1.01f);
        if(t<30000) {blink |= p[2]<.15f; gaze |= std::abs(p[0])>5;}
        if(t>=300000 && t<600000) doze |= p[4]<-.3f;
        if(t>=600000) assert(p[4]==-.9f && p[2]==.31f && p[0]==0);
    }
    assert(gaze && blink && doze);
    eyes.Reset(456);
    assert(eyes.At(0)==kNeutral);
    auto happy=Expression("happy");
    assert(AfterReply(happy,1999)==happy);
    assert(AfterReply(happy,3500)[4]==.5f);
    assert(AfterReply(happy,5000)==kNeutral);
    std::cout<<"30 min idle, wake, 5s reply fade OK\n";
}