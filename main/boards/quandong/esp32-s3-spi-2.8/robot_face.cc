#include "robot_face.h"

#include "application.h"
#include "board.h"
#include <esp_random.h>
#include "assets/lang_config.h"
#include "display/lvgl_display/lvgl_font.h"
#include "display/lvgl_display/lvgl_theme.h"

#include <algorithm>
#include <cmath>
#include <cstring>
#include <cstdio>
#include <string_view>
#include <utility>

LV_FONT_DECLARE(font_noto_sans_basic_30_4);
LV_FONT_DECLARE(font_noto_sans_basic_16_4);

namespace {
struct Run { int count; uint32_t argb; };
template<int W, int H>
struct Sprite {
    alignas(16) std::array<uint32_t, W*H> pixels{};
    lv_image_dsc_t Image() const {
        lv_image_dsc_t image{};
        image.header.magic = LV_IMAGE_HEADER_MAGIC;
        image.header.cf = LV_COLOR_FORMAT_ARGB8888;
        image.header.w = W;
        image.header.h = H;
        image.header.stride = W * 4;
        image.data_size = sizeof(pixels);
        image.data = reinterpret_cast<const uint8_t*>(pixels.data());
        return image;
    }
};

// Expand at compile time so the LCD sprites stay in flash, not the audio heap.
template<int W, int H>
constexpr Sprite<W,H> Expand(std::initializer_list<Run> runs) {
    Sprite<W,H> result;
    int index = 0;
    for (auto run : runs) {
        for (int i = 0; i < run.count; ++i) result.pixels[index++] = run.argb;
    }
    return result;
}
#include "winter_art.inc"

lv_obj_t* Decoration(lv_obj_t* parent, const lv_image_dsc_t& image) {
    auto* object = lv_image_create(parent);
    lv_image_set_src(object, &image);
    lv_obj_remove_flag(object, LV_OBJ_FLAG_CLICKABLE);
    return object;
}
constexpr uint32_t kBlue = 0x68c3ff;
constexpr uint32_t kAmber = 0xffd083;
constexpr int kTimerBarWidth = 228;
// Default to the classic face without winter decorations or the eye offset.
constexpr bool kWinterSkinEnabled = false;
// Rendering plus SPI transfers share time with audio. Panel scan timing is independent.
constexpr uint32_t kFramePeriodMs = 16;
bool Visible(DeviceState state) {
    return state == kDeviceStateStarting || state == kDeviceStateIdle ||
           state == kDeviceStateConnecting || state == kDeviceStateListening ||
           state == kDeviceStateSpeaking || state == kDeviceStateNotifying ||
           state == kDeviceStateUpgrading;
}
void Hidden(lv_obj_t* obj, bool hidden) {
    if (lv_obj_has_flag(obj, LV_OBJ_FLAG_HIDDEN) == hidden) return;
    if (hidden) lv_obj_add_flag(obj, LV_OBJ_FLAG_HIDDEN);
    else lv_obj_remove_flag(obj, LV_OBJ_FLAG_HIDDEN);
}
}

RobotFaceDisplay::~RobotFaceDisplay() {
    DisplayLockGuard lock(this);
    if (timer_) lv_timer_delete(timer_);
    if (face_) lv_obj_delete(face_);
}

void RobotFaceDisplay::SetupUI() {
    SpiLcdDisplay::SetupUI();
    auto* dark = LvglThemeManager::GetInstance().GetTheme("dark");
    if (dark && GetTheme() != dark) SpiLcdDisplay::SetTheme(dark);
    DisplayLockGuard lock(this);
    if (face_) return;
    face_ = lv_obj_create(lv_layer_top());
    lv_obj_remove_style_all(face_);
    lv_obj_remove_flag(face_, static_cast<lv_obj_flag_t>(LV_OBJ_FLAG_SCROLLABLE | LV_OBJ_FLAG_CLICKABLE));
    lv_obj_set_size(face_, width(), height());
    lv_obj_set_style_bg_color(face_, lv_color_hex(0x0b0c0d), 0);
    lv_obj_set_style_bg_opa(face_, LV_OPA_COVER, 0);
    for (size_t i = 0; i < eyes_.size(); ++i) {
        auto& eye = eyes_[i];
        eye = lv_canvas_create(face_);
        lv_canvas_set_buffer(eye, eye_pixels_[i].pixels.data(), kEyeWidth, kEyeHeight,
                             LV_COLOR_FORMAT_RGB565);
        lv_obj_remove_flag(eye, static_cast<lv_obj_flag_t>(LV_OBJ_FLAG_SCROLLABLE | LV_OBJ_FLAG_CLICKABLE));
    }
    if constexpr (kWinterSkinEnabled) {
        static const auto drift = kDrift.Image();
        static const auto cap = kCap.Image();
        static const auto pom = kPom.Image();
        snowbank_ = Decoration(face_, drift);
        lv_obj_set_pos(snowbank_, 0, 208);
        for (int i = 0; i < winter::kFlakes; ++i) {
            auto* flake = flakes_[i] = lv_obj_create(face_);
            lv_obj_remove_style_all(flake);
            lv_obj_remove_flag(flake, static_cast<lv_obj_flag_t>(LV_OBJ_FLAG_SCROLLABLE | LV_OBJ_FLAG_CLICKABLE));
            const int size = i % 5 == 0 ? 3 : 1 + i % 2;
            lv_obj_set_size(flake, size, size);
            lv_obj_set_style_bg_color(flake, lv_color_hex(i % 3 ? 0x82aaba : 0xeafaff), 0);
            lv_obj_set_style_bg_opa(flake, LV_OPA_COVER, 0);
            lv_obj_set_style_radius(flake, LV_RADIUS_CIRCLE, 0);
        }
        cap_ = Decoration(face_, cap);
        pom_ = Decoration(face_, pom);
    }
    label_ = lv_label_create(face_);
    lv_obj_set_width(label_, width() - 24);
    lv_obj_set_style_text_align(label_, LV_TEXT_ALIGN_CENTER, 0);
    auto font = GetTheme()->GetTextFont();
    if (font) lv_obj_set_style_text_font(label_, font->font(), 0);
    lv_obj_set_style_text_color(label_, lv_color_hex(0xedf5ff), 0);
    lv_obj_align(label_, LV_ALIGN_BOTTOM_MID, 0, -30);
    bar_ = lv_bar_create(face_);
    lv_obj_set_size(bar_, 226, 8);
    lv_obj_align(bar_, LV_ALIGN_CENTER, 0, 7);
    lv_obj_set_style_bg_color(bar_, lv_color_hex(kBlue), LV_PART_INDICATOR);
    timer_readout_ = lv_label_create(face_);
    lv_obj_set_style_text_font(timer_readout_, &font_noto_sans_basic_30_4, 0);
    lv_obj_set_style_text_align(timer_readout_, LV_TEXT_ALIGN_CENTER, 0);
    lv_obj_set_width(timer_readout_, width() - 24);
    lv_obj_align(timer_readout_, LV_ALIGN_TOP_MID, 0, 140);
    timer_caption_ = lv_label_create(face_);
    lv_obj_set_style_text_font(timer_caption_, &font_noto_sans_basic_16_4, 0);
    lv_obj_set_style_text_color(timer_caption_, lv_color_hex(0xedf5ff), 0);
    lv_obj_set_style_text_align(timer_caption_, LV_TEXT_ALIGN_CENTER, 0);
    lv_obj_set_size(timer_caption_, width() - 24, 23);
    lv_label_set_long_mode(timer_caption_, LV_LABEL_LONG_MODE_DOTS);
    lv_obj_align(timer_caption_, LV_ALIGN_TOP_MID, 0, 183);
    timer_bar_ = lv_bar_create(face_);
    lv_obj_set_size(timer_bar_, kTimerBarWidth, 5);
    lv_obj_align(timer_bar_, LV_ALIGN_TOP_MID, 0, 209);
    lv_bar_set_range(timer_bar_, 0, kTimerBarWidth);
    lv_obj_set_style_bg_color(timer_bar_, lv_color_hex(0x222d38), LV_PART_MAIN);
    for (auto part : {LV_PART_MAIN, LV_PART_INDICATOR}) {
        lv_obj_set_style_pad_all(timer_bar_, 0, part);
        lv_obj_set_style_radius(timer_bar_, LV_RADIUS_CIRCLE, part);
    }
    Hidden(timer_readout_, true);
    Hidden(timer_caption_, true);
    Hidden(timer_bar_, true);
    Hidden(face_, true);
    timer_ = lv_timer_create([](lv_timer_t* timer) {
        static_cast<RobotFaceDisplay*>(lv_timer_get_user_data(timer))->Render();
    }, kFramePeriodMs, this);
    auto* refresh = lv_display_get_refr_timer(lv_obj_get_display(face_));
    if (refresh) lv_timer_set_period(refresh, kFramePeriodMs);
}

void RobotFaceDisplay::SetLocalTimer(const local_timer::Snapshot& snapshot) {
    // Keep LVGL and SPI work on their task, not the application/audio path.
    std::lock_guard lock(timer_snapshot_mutex_);
    pending_timer_snapshot_ = snapshot;
}

bool RobotFaceDisplay::SetEmotion(const char* emotion) {
    if (!emotion) return false;
    if (!Visible(Application::GetInstance().GetDeviceState()) || !face_) {
        return SpiLcdDisplay::SetEmotion(emotion);
    }
    DisplayLockGuard lock(this);
    const std::string_view name(emotion);
    mood_.Retarget(eye_motion::Expression(name), lv_tick_get(), name == "sleepy" ? 680 : 410);
    return true;
}

void RobotFaceDisplay::SetTheme(Theme* theme) {
    DisplayLockGuard lock(this);
    SpiLcdDisplay::SetTheme(theme);
    // The top-layer label is outside the widgets updated by LcdDisplay::SetTheme.
    // Rebind before SetTextFont releases the old font owner.
    if (label_) lv_obj_set_style_text_font(label_, theme->GetTextFont()->font(), 0);
}

void RobotFaceDisplay::SetStatus(const char* status) {
    SpiLcdDisplay::SetStatus(status);
    if (!face_ || !status) return;
    DisplayLockGuard lock(this);
    const std::string_view text(status);
    show_stock_status_ = text == Lang::Strings::ERROR || text == Lang::Strings::SCANNING_WIFI ||
                         text == Lang::Strings::ACTIVATION;
    show_service_eyes_ = text == Lang::Strings::CHECKING_NEW_VERSION ||
                         text == Lang::Strings::LOADING_PROTOCOL;
    if (show_service_eyes_) lv_label_set_text(label_, status);
}

void RobotFaceDisplay::SetChatMessage(const char* role, const char* content) {
    SpiLcdDisplay::SetChatMessage(role, content);
    if (!face_ || !role || !content || std::strcmp(role, "system") != 0 ||
        Application::GetInstance().GetDeviceState() != kDeviceStateUpgrading) return;
    DisplayLockGuard lock(this);
    int percent = 0;
    int used = 0;
    if (std::sscanf(content, "%d%%%n", &percent, &used) == 1 && used > 0) {
        progress_ = std::clamp(percent, 0, 100);
    } else if (std::strcmp(content, "Upgrade successful, rebooting...") == 0) {
        rebooting_ = true;
    }
}

void RobotFaceDisplay::UpdateScene(DeviceState state) {
    if (state_ == state) return;
    if (state != kDeviceStateUpgrading) {
        progress_ = -1;
        rebooting_ = false;
    }
    since_ = lv_tick_get();
    if (state_ == kDeviceStateSpeaking) {
        reply_end_ = since_;
        keep_reply_ = last_reply_ != eye_motion::kNeutral;
    }
    if (state_ == kDeviceStateIdle) {
        // Continue from the rendered lids, not the neutral underlying animation.
        state_pose_.from = state_pose_.to = idle_pose_;
        state_pose_.started = since_;
        keep_reply_ = false;
    }
    state_ = state;
    if (state == kDeviceStateIdle) {
        idle_.Reset(esp_random());
        mood_.Retarget(eye_motion::kNeutral, since_, 410);
    }
    displayed_progress_ = -1;
    displayed_reboot_ = false;
    Hidden(face_, !Visible(state));
    Hidden(label_, state != kDeviceStateUpgrading && state != kDeviceStateConnecting);
    Hidden(bar_, true);
    for (auto* eye : eyes_) Hidden(eye, state == kDeviceStateUpgrading);
    if (state == kDeviceStateConnecting) lv_label_set_text(label_, Lang::Strings::CONNECTING);
    if (state == kDeviceStateUpgrading) lv_label_set_text(label_, Lang::Strings::UPGRADING);
}

void RobotFaceDisplay::Render() {
    UpdateScene(Application::GetInstance().GetDeviceState());
    std::optional<local_timer::Snapshot> snapshot;
    {
        std::lock_guard lock(timer_snapshot_mutex_);
        snapshot.swap(pending_timer_snapshot_);
    }
    if (snapshot) {
        timer_snapshot_ = std::move(*snapshot);
        displayed_seconds_ = -1;
        lv_label_set_text(timer_caption_, timer_snapshot_.label.c_str());
    }
    const bool service = state_ == kDeviceStateActivating && show_service_eyes_;
    const auto now = esp_timer_get_time();
    const auto tick = lv_tick_get();
    const bool done = timer_snapshot_.phase == local_timer::Phase::Alert && now < timer_snapshot_.until_us;
    const bool running = timer_snapshot_.RemainingUs(now) > 0;
    const bool timer_scene = state_ == kDeviceStateIdle && (done || (running && !show_stock_status_));
    const auto lift_at = [this, tick]() {
        const float u = eye_motion::Ease((tick - timer_lift_since_) / 230.f);
        return timer_lift_from_ + ((timer_scene_ ? -22.f : 0.f) - timer_lift_from_) * u;
    };
    if (timer_scene != timer_scene_) {
        timer_lift_from_ = state_ == kDeviceStateIdle ? lift_at() : 0.f;
        timer_lift_since_ = tick;
        timer_scene_ = timer_scene;
    }
    const bool visible = ((Visible(state_) || service) && !show_stock_status_) || timer_scene;
    const auto age = lv_tick_elaps(since_);
    const uint8_t level = visible && state_ == kDeviceStateIdle && !timer_scene ?
                          eye_motion::IdleEyes::Brightness(age) : 100;
    if (dim_ != level) {
        if (auto* light = Board::GetInstance().GetBacklight()) {
            if (dim_ == 100) previous_light_ = light->brightness();
            light->SetBrightness((previous_light_ * level + 50) / 100, false);
        }
        dim_ = level;
    }
    Hidden(face_, !visible);
    if (!visible) return;
    Hidden(timer_readout_, !timer_scene);
    Hidden(timer_caption_, !timer_scene || timer_snapshot_.label.empty());
    Hidden(timer_bar_, !timer_scene);
    Hidden(label_, !service && state_ != kDeviceStateConnecting && state_ != kDeviceStateUpgrading);
    if constexpr (kWinterSkinEnabled) {
        const bool plain = timer_scene || service || state_ == kDeviceStateStarting ||
                           state_ == kDeviceStateConnecting || state_ == kDeviceStateUpgrading;
        Hidden(cap_, plain);
        Hidden(pom_, plain);
        Hidden(snowbank_, plain);
        for (auto* flake : flakes_) Hidden(flake, plain);
    }
    if (state_ == kDeviceStateUpgrading) {
        Hidden(bar_, rebooting_ || progress_ < 0);
        if (rebooting_ && !displayed_reboot_) {
            lv_label_set_text_static(label_, "Перезапуск…");
            displayed_reboot_ = true;
        } else if (!rebooting_ && progress_ >= 0 && displayed_progress_ != progress_) {
            lv_bar_set_value(bar_, progress_, LV_ANIM_OFF);
            lv_label_set_text_fmt(label_, "%d%% · %s", progress_, Lang::Strings::UPGRADING);
            displayed_progress_ = progress_;
        }
        return;
    }
    if (timer_scene) {
        DrawTimer(tick, now, done, lift_at());
        return;
    }
    DrawEyes(lv_tick_elaps(since_), state_ == kDeviceStateStarting,
             state_ == kDeviceStateConnecting || service, state_ == kDeviceStateIdle ? lift_at() : 0.f);
}

void RobotFaceDisplay::DrawTimer(uint32_t tick, int64_t now, bool done, float lift) {
    const int phase = static_cast<int>((tick + 1800) % 5300) - 5200;
    const float open = phase >= -180 && phase <= 0 ? .10f + .90f * std::abs((phase + 90) / 90.f) : 1.f;
    const int h = std::lround((done ? 46.f : 82.f * open) * 4);
    const int y = std::lround((114.f + lift + 1.8f * std::sin((tick % 8482) / 1350.f)) * 4);
    for (size_t i = 0; i < eyes_.size(); ++i) {
        DrawEye(i, h, done ? 64 : 0, 0, 0, 0, y % 4);
        lv_obj_set_pos(eyes_[i], 110 + 100 * i - kEyeWidth / 2, y / 4 - kEyeHeight / 2);
    }
    const int seconds = done ? 0 : timer_snapshot_.SecondsLeft(now);
    if (displayed_seconds_ != seconds) {
        if (done) lv_label_set_text_static(timer_readout_, "Время вышло");
        else if (seconds >= 3600) {
            lv_label_set_text_fmt(timer_readout_, "%02d:%02d:%02d", seconds / 3600, seconds / 60 % 60, seconds % 60);
        } else lv_label_set_text_fmt(timer_readout_, "%02d:%02d", seconds / 60, seconds % 60);
        const auto color = lv_color_hex(seconds <= 5 ? kAmber : kBlue);
        lv_obj_set_style_text_color(timer_readout_, color, 0);
        lv_obj_set_style_bg_color(timer_bar_, color, LV_PART_INDICATOR);
        displayed_seconds_ = seconds;
    }
    const int progress = done ? kTimerBarWidth : static_cast<int>(
        (kTimerBarWidth * timer_snapshot_.RemainingUs(now) + timer_snapshot_.duration_us - 1) /
        timer_snapshot_.duration_us);
    if (lv_bar_get_value(timer_bar_) != progress) lv_bar_set_value(timer_bar_, progress, LV_ANIM_OFF);
}

void RobotFaceDisplay::DrawEyes(uint32_t age, bool boot, bool connecting, float extra_lift) {
    constexpr float pi = 3.14159265f;
    const bool speaking = state_ == kDeviceStateSpeaking || state_ == kDeviceStateNotifying;
    const auto phase = age % 9100;
    const float nod = std::sin(age / 265.0f);
    const uint32_t now = lv_tick_get();
    auto target = eye_motion::kNeutral;
    if (connecting) target[2] = target[3] = .64f;
    if (speaking) target[2] = target[3] = .77f;
    if (state_ == kDeviceStateListening) { target[1] = -6; target[2] = target[3] = 1.16f; }
    state_pose_.Retarget(target, now, 370);
    auto state = state_pose_.At(now);
    auto expression = mood_.At(now);
    if (state_ == kDeviceStateSpeaking) last_reply_ = mood_.to;
    if (keep_reply_ && now - reply_end_ >= 5000) keep_reply_ = false;
    if (state_ == kDeviceStateIdle) {
        const auto rest = idle_.At(age);
        const auto blend = eye_motion::Ease(age / 410.f);
        const auto boundary = age >= 600000 ? 600000u : age >= 300000 ? 300000u :
                              age >= 120000 ? 120000u : age >= 30000 ? 30000u : 0u;
        const auto duration = boundary == 600000 ? 1250u : 410u;
        if (boundary != rest_boundary_) {
            rest_boundary_ = boundary;
            rest_from_ = idle_pose_;
        }
        const float fade = eye_motion::Ease(static_cast<float>(age-boundary)/duration);
        for (size_t i=0; i<state.size(); ++i) {
            if (boundary && age-boundary < duration) {
                state[i] = rest_from_[i] + (rest[i]-rest_from_[i])*fade;
            } else {
                state[i] += (rest[i]-state[i])*blend;
            }
        }
        idle_pose_ = state;
    }
    if (keep_reply_ && (state_ == kDeviceStateIdle || state_ == kDeviceStateListening) &&
        mood_.to == eye_motion::kNeutral) {
        expression = eye_motion::AfterReply(last_reply_, now-reply_end_);
    }
    float x = state[0], y = state[1] + extra_lift;
    expression[4] = std::clamp(expression[4]+state[4], -1.f, 1.f);
    const auto [look,lift,mood_left,mood_right,arc,mood_tilt,slope,lid,bounce] = expression;
    const auto mood_age = now - mood_.started;
    if (bounce > 0) y += bounce * std::sin(mood_age / (mood_.to[8] == 5 ? 53.f : 94.f));
    if (speaking) {
        x += 3 * std::sin(age / 715.f);
        y += 2 * std::sin(age / 650.f);
    }
    x += look;
    y += lift + (speaking ? -3 * nod * eye_motion::Ease(age / 370.0f) : 0);
    float open = 1;
    if (boot) open *= std::min(1.0f, .10f + age / 630.0f);
    if (connecting || speaking) open *= 1 + .14f * nod * eye_motion::Ease(age / 370.0f);
    if (state_ != kDeviceStateIdle && ((phase > 3890 && phase < 4060) ||
        (phase > 7710 && phase < 7880) || (phase > 7980 && phase < 8150))) {
        const auto start = phase < 4060 ? 3890 : (phase < 7880 ? 7710 : 7980);
        open *= 1 - .92f * std::sin(pi * (phase - start) / 170);
    }
    if (kWinterSkinEnabled && !connecting && !boot) {
        const auto frame = now / 80;
        if (winter_frame_ != frame) {
            winter_frame_ = frame;
            for (int i = 0; i < winter::kFlakes; ++i) {
                const auto flake = winter::Snow(i, frame);
                lv_obj_set_pos(flakes_[i], flake.x, flake.y);
            }
        }
        y += 19;
        // Blinking must not drag the cap down across the eye.
        const auto hat = winter::Hat(x, 114 + y - 41 * mood_left - 9 * std::max(arc, 0.f), frame);
        lv_obj_set_pos(cap_, hat.x, hat.y);
        lv_obj_set_pos(pom_, hat.pom_x, hat.pom_y);
    }
    for (size_t i = 0; i < eyes_.size(); ++i) {
        const float scale = state[2+i] * (i == 0 ? mood_left : mood_right);
        const int h = static_cast<int>(std::lround(std::clamp(82 * open * scale, 4.f, 115.f) * 4));
        const int px = static_cast<int>(std::lround((110 + 100 * i + x) * 4));
        const int py = static_cast<int>(std::lround((114 + y + (i ? mood_tilt : 0)) * 4));
        const float mirror = i ? -64.f : 64.f;
        DrawEye(i, h, std::lround(arc * 64), std::lround(slope * mirror),
                std::lround(lid * mirror), px % 4, py % 4);
        lv_obj_set_pos(eyes_[i], px / 4 - kEyeWidth / 2, py / 4 - kEyeHeight / 2);
    }
}

void RobotFaceDisplay::DrawEye(size_t index, int height, int bend, int slope, int lid, int sub_x, int sub_y) {
    auto& eye = eye_pixels_[index];
    if (eye.height == height && eye.bend == bend && eye.slope == slope && eye.lid == lid &&
        eye.sub_x == sub_x && eye.sub_y == sub_y) return;
    eye.slope = slope;
    eye.lid = lid;
    eye.height = height;
    eye.bend = bend;
    eye.sub_x = sub_x;
    eye.sub_y = sub_y;
    static const auto shades = [] {
        std::array<uint16_t, 17> colors{};
        for (size_t i = 0; i < colors.size(); ++i) {
            const auto black = lv_color_hex(0x0b0c0d);
            const auto blue = lv_color_hex(kBlue);
            colors[i] = lv_color_to_u16(lv_color_make(
                (black.red * (16-i) + blue.red * i) / 16,
                (black.green * (16-i) + blue.green * i) / 16,
                (black.blue * (16-i) + blue.blue * i) / 16));
        }
        return colors;
    }();
    const float h = height * .125f;
    const float center = kEyeHeight / 2 + sub_y * .25f;
    const float arc = bend / 64.0f;
    const float half_width = 32.5f;
    int top = kEyeHeight;
    int bottom = 0;
    if (eye.top < eye.bottom) {
        std::fill_n(eye.pixels.data() + eye.top * kEyeWidth, (eye.bottom - eye.top) * kEyeWidth, shades.front());
    } else {
        eye.pixels.fill(shades.front());
    }
    for (int x = 0; x < kEyeWidth; ++x) {
        const float dx = x + .5f - kEyeWidth * .5f - sub_x * .25f;
        const float side_coverage = std::clamp(half_width + .5f - std::abs(dx), 0.f, 1.f);
        if (side_coverage == 0) continue;
        const auto [upper, lower] = eye_motion::Column(dx, h, arc, slope / 64.f, lid / 64.f);
        const float low = center + upper;
        const float high = center + lower;
        if (high <= low) continue;
        const int start = std::max(0, static_cast<int>(std::floor(low)));
        const int end = std::min(kEyeHeight, static_cast<int>(std::ceil(high)));
        if (start >= end) continue;
        top = std::min(top, start);
        bottom = std::max(bottom, end);
        const auto solid = shades[static_cast<int>(side_coverage * 16 + .5f)];
        for (int y = start + 1; y < end - 1; ++y) eye.pixels[y * kEyeWidth + x] = solid;
        for (const int y : {start, end - 1}) {
            if (y < start || y >= end) continue;
            const float coverage = std::max(0.f, std::min(high, y + 1.f) - std::max(low, static_cast<float>(y)));
            eye.pixels[y * kEyeWidth + x] = shades[static_cast<int>(coverage * side_coverage * 16 + .5f)];
        }
    }
    const int dirty_top = std::min(eye.top, top);
    const int dirty_bottom = std::max(eye.bottom, bottom);
    eye.top = top;
    eye.bottom = bottom;
    lv_area_t dirty;
    lv_obj_get_coords(eyes_[index], &dirty);
    dirty.y2 = dirty.y1 + dirty_bottom - 1;
    dirty.y1 += dirty_top;
    lv_obj_invalidate_area(eyes_[index], &dirty);
}