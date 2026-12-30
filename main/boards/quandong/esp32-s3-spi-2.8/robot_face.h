#pragma once

#include "display/lcd_display.h"
#include "device_state.h"
#include "idle_eyes.h"
#include "local_timer.h"
#include "winter_skin.h"

#include <array>
#include <mutex>

class RobotFaceDisplay final : public SpiLcdDisplay {
public:
    using SpiLcdDisplay::SpiLcdDisplay;
    ~RobotFaceDisplay() override;
    void SetupUI() override;
    bool SetEmotion(const char* emotion) override;
    bool SupportsLocalTimer() const override { return true; }
    void SetLocalTimer(const local_timer::Snapshot& snapshot) override;
    void SetStatus(const char* status) override;
    void SetTheme(Theme* theme) override;
    void SetChatMessage(const char* role, const char* content) override;

private:

    void Render();
    void UpdateScene(DeviceState state);
    void DrawEyes(uint32_t age, bool boot, bool connecting, float extra_lift);
    void DrawTimer(uint32_t tick, int64_t now, bool done, float lift);
    void DrawEye(size_t index, int height, int bend, int slope, int lid, int sub_x, int sub_y);

    static constexpr int kEyeWidth = 72;
    static constexpr int kEyeHeight = 120;
    struct EyePixels {
        alignas(16) std::array<uint16_t, kEyeWidth * kEyeHeight> pixels{};
        int height = 0;
        int bend = -1;
        int slope = 0;
        int lid = 0;
        int sub_x = 0;
        int sub_y = 0;
        int top = kEyeHeight;
        int bottom = 0;
    };

    lv_obj_t* face_ = nullptr;
    std::array<lv_obj_t*, 2> eyes_{};
    std::array<EyePixels, 2> eye_pixels_{};
    lv_obj_t* cap_ = nullptr;
    lv_obj_t* pom_ = nullptr;
    lv_obj_t* snowbank_ = nullptr;
    std::array<lv_obj_t*, winter::kFlakes> flakes_{};
    uint32_t winter_frame_ = UINT32_MAX;
    lv_obj_t* label_ = nullptr;
    lv_obj_t* bar_ = nullptr;
    lv_obj_t* timer_readout_ = nullptr;
    lv_obj_t* timer_caption_ = nullptr;
    lv_obj_t* timer_bar_ = nullptr;
    std::mutex timer_snapshot_mutex_;
    std::optional<local_timer::Snapshot> pending_timer_snapshot_;
    local_timer::Snapshot timer_snapshot_;
    int displayed_seconds_ = -1;
    uint32_t timer_lift_since_ = 0;
    float timer_lift_from_ = 0;
    bool timer_scene_ = false;
    lv_timer_t* timer_ = nullptr;
    DeviceState state_ = kDeviceStateUnknown;
    eye_motion::IdleEyes idle_;
    eye_motion::Pose idle_pose_ = eye_motion::kNeutral;
    eye_motion::Pose last_reply_ = eye_motion::kNeutral;
    eye_motion::Pose rest_from_ = eye_motion::kNeutral;
    uint32_t rest_boundary_ = 0;
    uint32_t reply_end_ = 0;
    bool keep_reply_ = false;
    uint8_t dim_ = 100;
    uint8_t previous_light_ = 100;
    eye_motion::Transition mood_;
    eye_motion::Transition state_pose_;
    uint32_t since_ = 0;
    int progress_ = -1;
    bool rebooting_ = false;
    bool show_stock_status_ = false;
    bool show_service_eyes_ = false;
    int displayed_progress_ = -1;
    bool displayed_reboot_ = false;
};