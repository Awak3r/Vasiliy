#include "ota.h"
#include "ota_resume.h"
#include "intercom.h"
#include <psa/crypto.h>
#include "assets/lang_config.h"
#include "cjson_utils.h"
#include "protocols/protocol.h"
#include "settings.h"
#include "system_info.h"

#include <freertos/FreeRTOS.h>
#include <freertos/task.h>
#include <cJSON.h>
#include <esp_log.h>
#include <esp_partition.h>
#include <esp_ota_ops.h>
#include <esp_app_format.h>
#include <esp_efuse.h>
#include <esp_efuse_table.h>
#include <esp_heap_caps.h>
#include <http_parser.h>
#include <strings.h>
#ifdef SOC_HMAC_SUPPORTED
#include <esp_hmac.h>
#endif

#include <algorithm>
#include <cctype>
#include <charconv>
#include <cstring>
#include <expected>
#include <system_error>
#include <vector>

#define TAG "Ota"

bool Ota::IsValidUrl(std::string_view url) {
    if (url.empty()) {
        return true;
    }
    if (url.size() > kMaxUrlLength ||
        !((url.size() >= 7 && strncasecmp(url.data(), "http://", 7) == 0) ||
          (url.size() >= 8 && strncasecmp(url.data(), "https://", 8) == 0))) {
        return false;
    }

    for (std::size_t i = 0; i < url.size(); ++i) {
        const auto c = static_cast<unsigned char>(url[i]);
        if (c <= ' ' || c >= 0x7f || c == '\\') {
            return false;
        }
        if (c == '%' &&
            (i + 2 >= url.size() || !std::isxdigit(static_cast<unsigned char>(url[i + 1])) ||
             !std::isxdigit(static_cast<unsigned char>(url[i + 2])))) {
            return false;
        }
    }

    http_parser_url parsed{};
    return http_parser_parse_url(url.data(), url.size(), 0, &parsed) == 0 &&
           (parsed.field_set & (1 << UF_SCHEMA)) && (parsed.field_set & (1 << UF_HOST)) &&
           parsed.field_data[UF_HOST].len > 0 &&
           (!(parsed.field_set & (1 << UF_PORT)) || parsed.port > 0);
}

Ota::Ota() {
#ifdef ESP_EFUSE_BLOCK_USR_DATA
    // USER_DATA may contain board metadata instead of a textual serial number.
    uint8_t serial_number[32] = {0};
    if (esp_efuse_read_field_blob(ESP_EFUSE_USER_DATA, serial_number, 32 * 8) == ESP_OK) {
        const auto data_end = serial_number + sizeof(serial_number);
        const auto text_end = std::find(serial_number, data_end, uint8_t{0});
        const bool printable = std::all_of(
            serial_number, text_end, [](uint8_t byte) { return byte >= 0x20 && byte <= 0x7E; });
        const bool non_blank =
            std::any_of(serial_number, text_end, [](uint8_t byte) { return byte != ' '; });
        const bool zero_padding =
            std::all_of(text_end, data_end, [](uint8_t byte) { return byte == 0; });
        if (printable && non_blank && zero_padding) {
            serial_number_.assign(reinterpret_cast<const char*>(serial_number),
                                  text_end - serial_number);
            has_serial_number_ = true;
        } else if (std::any_of(serial_number, data_end, [](uint8_t byte) { return byte != 0; })) {
            ESP_LOGW(TAG, "Ignoring non-textual or blank eFuse serial number; using activation v1");
        }
    }
#endif
}

Ota::~Ota() {
}

std::string Ota::GetCheckVersionUrl() {
    Settings settings("wifi", false);
    std::string url = settings.GetString("ota_url");
#if defined(CONFIG_BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD) && CONFIG_LOG_MAXIMUM_LEVEL <= 3
    // Keep the installed credential in NVS; never send that URL to the relay.
    if (url.rfind("https://ota.awak3r.ru/voice/bootstrap/", 0) == 0) return intercom::kFxBootstrap;
#endif
    if (!IsValidUrl(url)) {
        ESP_LOGW(TAG, "Ignoring invalid saved OTA URL; using the default");
        url.clear();
    }
    if (url.empty()) {
        url = CONFIG_OTA_URL;
    }
    return url;
}

std::unique_ptr<Http> Ota::SetupHttp() {
    auto& board = Board::GetInstance();
    auto network = board.GetNetwork();
    auto http = network->CreateHttp(0);
    auto user_agent = SystemInfo::GetUserAgent();
    http->SetHeader("Activation-Version", has_serial_number_ ? "2" : "1");
    http->SetHeader("Device-Id", SystemInfo::GetMacAddress().c_str());
    http->SetHeader("Client-Id", board.GetUuid());
    if (has_serial_number_) {
        http->SetHeader("Serial-Number", serial_number_.c_str());
        ESP_LOGI(TAG, "Setup HTTP, User-Agent: %s, Serial-Number: %s", user_agent.c_str(), serial_number_.c_str());
    }
    http->SetHeader("User-Agent", user_agent);
    http->SetHeader("Accept-Language", Lang::CODE);
    http->SetHeader("Content-Type", "application/json");

    return http;
}

// Device-facing OTA contract: docs/ota.md.
NetworkResult<> Ota::CheckVersion() {
    auto& board = Board::GetInstance();
    auto app_desc = esp_app_get_description();

    // Check if there is a new firmware version available
    current_version_ = app_desc->version;
    ESP_LOGI(TAG, "Current version: %s", current_version_.c_str());

    std::string url = GetCheckVersionUrl();
    if (url.empty() || !IsValidUrl(url)) {
        ESP_LOGE(TAG, "Check version URL is not properly set");
        return std::unexpected(NetworkError::InvalidArgument());
    }

    auto http = SetupHttp();

    std::string data;
    if (url == intercom::kFxBootstrap) {
        Settings ws("websocket", false);
        auto auth = intercom::Authorization(ws.GetString("token"));
        if (auth.empty() || psa_crypto_init() != PSA_SUCCESS) {
            return std::unexpected(NetworkError::ProtocolError());
        }
        auto input = "vasiliy-fx-ota-v1:" + auth.substr(7);
        uint8_t digest[32];
        size_t size = 0;
        if (psa_hash_compute(PSA_ALG_SHA_256, reinterpret_cast<const uint8_t*>(input.data()),
                             input.size(), digest, sizeof(digest), &size) != PSA_SUCCESS || size != 32) {
            return std::unexpected(NetworkError::ProtocolError());
        }
        auto hex = [](const uint8_t* bytes) {
            constexpr char digits[] = "0123456789abcdef";
            std::string result;
            for (int i = 0; i < 32; ++i) {
                result += digits[bytes[i] >> 4];
                result += digits[bytes[i] & 15];
            }
            return result;
        };
        http->SetHeader("Authorization", "Bearer " + hex(digest));
        data = R"({"board":{"name":"quandong-s3-dev"},"application":{"version":")" + current_version_ +
               R"(","elf_sha256":")" + hex(app_desc->app_elf_sha256) + R"("}})";
    } else {
        data = board.GetSystemInfoJson();
    }
    const auto root_start = data.find_first_not_of(" \r\n\t");
    const auto root_end = data.find_last_not_of(" \r\n\t");
    if (root_start != std::string::npos && data[root_start] == '{' && data[root_end] == '}') {
        CJsonUniquePtr protocol(cJSON_CreateObject());
        if (protocol == nullptr) {
            return std::unexpected(NetworkError::ProtocolError());
        }
        Protocol::AddClientCapabilities(protocol.get(), false);
        CJsonStringUniquePtr encoded(cJSON_PrintUnformatted(protocol.get()));
        if (encoded == nullptr) {
            return std::unexpected(NetworkError::ProtocolError());
        }
        // The board returns a root object. Append the serialized property without building
        // a second tree of device/partition information on memory-constrained targets.
        const auto first_property = data.find_first_not_of(" \r\n\t", root_start + 1);
        data.insert(root_end, std::string(first_property == root_end ? "" : ",") +
                                  "\"protocol\":" + encoded.get());
    }
    std::string method = data.length() > 0 ? "POST" : "GET";
    http->SetContent(std::move(data));

    if (auto opened = http->Open(method, url); !opened) {
        ESP_LOGE(TAG, "Failed to open HTTP connection: %s", opened.error().ToString().c_str());
        return opened;
    }

    auto status_code = http->GetStatusCode();
    if (!status_code) {
        ESP_LOGE(TAG, "Failed to read HTTP status: %s", status_code.error().ToString().c_str());
        return std::unexpected(status_code.error());
    }
    if (*status_code != 200) {
        ESP_LOGE(TAG, "Failed to check version, status code: %d", *status_code);
        return std::unexpected(NetworkError::HttpFailed(*status_code));
    }

    data = http->ReadAll();
    http->Close();

    // Response: { "firmware": { "version": "1.0.0", "url": "http://" } }
    // Parse the JSON response and check if the version is newer
    // If it is, set has_new_version_ to true and store the new version and URL
    
    cJSON *root = cJSON_Parse(data.c_str());
    if (root == NULL) {
        ESP_LOGE(TAG, "Failed to parse JSON response");
        return std::unexpected(NetworkError::ProtocolError());
    }

    if (url == intercom::kFxBootstrap) {
        // The relay cannot provision a token, a broker or another update host.
        for (auto item = root->child; item; item = item->next) {
            if (!item->string || (strcmp(item->string, "server_time") && strcmp(item->string, "firmware"))) {
                cJSON_Delete(root);
                return std::unexpected(NetworkError::ProtocolError());
            }
        }
        auto fw = cJSON_GetObjectItem(root, "firmware");
        auto link = fw ? cJSON_GetObjectItem(fw, "url") : nullptr;
        if (fw && (!cJSON_IsString(link) || !intercom::FxFirmware(link->valuestring))) {
            cJSON_Delete(root);
            return std::unexpected(NetworkError::ProtocolError());
        }
        auto ws = cJSON_AddObjectToObject(root, "websocket");
        if (!ws || !cJSON_AddStringToObject(ws, "url", intercom::kFxVoice.data()) ||
            !cJSON_AddNumberToObject(ws, "version", 1)) {
            cJSON_Delete(root);
            return std::unexpected(NetworkError::ProtocolError());
        }
    }
    has_activation_code_ = false;
    has_activation_challenge_ = false;
    cJSON *activation = cJSON_GetObjectItem(root, "activation");
    if (cJSON_IsObject(activation)) {
        cJSON* message = cJSON_GetObjectItem(activation, "message");
        if (cJSON_IsString(message)) {
            activation_message_ = message->valuestring;
        }
        cJSON* code = cJSON_GetObjectItem(activation, "code");
        if (cJSON_IsString(code)) {
            activation_code_ = code->valuestring;
            has_activation_code_ = true;
        }
        cJSON* challenge = cJSON_GetObjectItem(activation, "challenge");
        if (cJSON_IsString(challenge)) {
            activation_challenge_ = challenge->valuestring;
            has_activation_challenge_ = true;
        }
        cJSON* timeout_ms = cJSON_GetObjectItem(activation, "timeout_ms");
        if (cJSON_IsNumber(timeout_ms)) {
            activation_timeout_ms_ = timeout_ms->valueint;
        }
    }

    has_mqtt_config_ = false;
    cJSON *mqtt = cJSON_GetObjectItem(root, "mqtt");
    if (cJSON_IsObject(mqtt)) {
        Settings settings("mqtt", true);
        cJSON *item = NULL;
        cJSON_ArrayForEach(item, mqtt) {
            if (cJSON_IsString(item)) {
                if (settings.GetString(item->string) != item->valuestring) {
                    settings.SetString(item->string, item->valuestring);
                }
            } else if (cJSON_IsNumber(item)) {
                if (settings.GetInt(item->string) != item->valueint) {
                    settings.SetInt(item->string, item->valueint);
                }
            }
        }
        has_mqtt_config_ = true;
    } else {
        ESP_LOGI(TAG, "No mqtt section found !");
    }

    has_websocket_config_ = false;
    cJSON *websocket = cJSON_GetObjectItem(root, "websocket");
    if (cJSON_IsObject(websocket)) {
        Settings settings("websocket", true);
        cJSON *item = NULL;
        cJSON_ArrayForEach(item, websocket) {
            if (cJSON_IsString(item)) {
                if (settings.GetString(item->string) != item->valuestring) {
                    settings.SetString(item->string, item->valuestring);
                }
            } else if (cJSON_IsNumber(item)) {
                if (settings.GetInt(item->string) != item->valueint) {
                    settings.SetInt(item->string, item->valueint);
                }
            }
        }
        has_websocket_config_ = true;
    } else {
        ESP_LOGI(TAG, "No websocket section found!");
    }

    has_server_time_ = false;
    cJSON *server_time = cJSON_GetObjectItem(root, "server_time");
    if (cJSON_IsObject(server_time)) {
        cJSON *timestamp = cJSON_GetObjectItem(server_time, "timestamp");
        cJSON *timezone_offset = cJSON_GetObjectItem(server_time, "timezone_offset");
        
        if (cJSON_IsNumber(timestamp)) {
            // 设置系统时间
            struct timeval tv;
            double ts = timestamp->valuedouble;
            
            // 如果有时区偏移，计算本地时间
            if (cJSON_IsNumber(timezone_offset)) {
                ts += (timezone_offset->valueint * 60 * 1000); // 转换分钟为毫秒
            }
            
            tv.tv_sec = (time_t)(ts / 1000);  // 转换毫秒为秒
            tv.tv_usec = (suseconds_t)((long long)ts % 1000) * 1000;  // 剩余的毫秒转换为微秒
            settimeofday(&tv, NULL);
            has_server_time_ = true;
        }
    } else {
        ESP_LOGW(TAG, "No server_time section found!");
    }

    has_new_version_ = false;
    cJSON *firmware = cJSON_GetObjectItem(root, "firmware");
    if (cJSON_IsObject(firmware)) {
        cJSON *version = cJSON_GetObjectItem(firmware, "version");
        if (cJSON_IsString(version)) {
            firmware_version_ = version->valuestring;
        }
        cJSON *url = cJSON_GetObjectItem(firmware, "url");
        if (cJSON_IsString(url)) {
            firmware_url_ = url->valuestring;
        }

        if (cJSON_IsString(version) && cJSON_IsString(url)) {
            // Check if the version is newer, for example, 0.1.0 is newer than 0.0.1
            has_new_version_ = IsNewVersionAvailable(current_version_, firmware_version_);
            if (has_new_version_) {
                ESP_LOGI(TAG, "New version available: %s", firmware_version_.c_str());
            } else {
                ESP_LOGI(TAG, "Current is the latest version");
            }
            // If the force flag is set to 1, the given version is forced to be installed
            cJSON *force = cJSON_GetObjectItem(firmware, "force");
            if (cJSON_IsNumber(force) && force->valueint == 1) {
                has_new_version_ = true;
            }
        }
    } else {
        ESP_LOGW(TAG, "No firmware section found!");
    }

    cJSON_Delete(root);
    return {};
}

void Ota::MarkCurrentVersionValid() {
    auto partition = esp_ota_get_running_partition();
    if (strcmp(partition->label, "factory") == 0) {
        ESP_LOGI(TAG, "Running from factory partition, skipping");
        return;
    }

    ESP_LOGI(TAG, "Running partition: %s", partition->label);
    esp_ota_img_states_t state;
    if (esp_ota_get_state_partition(partition, &state) != ESP_OK) {
        ESP_LOGE(TAG, "Failed to get state of partition");
        return;
    }

    if (state == ESP_OTA_IMG_PENDING_VERIFY) {
        const esp_err_t err = esp_ota_mark_app_valid_cancel_rollback();
        if (err != ESP_OK) {
            ESP_LOGE(TAG, "Failed to mark firmware as valid on %s: %s",
                     partition->label, esp_err_to_name(err));
            return;
        }
        ESP_LOGI(TAG, "Firmware marked valid on %s", partition->label);
    }
}

bool Ota::Upgrade(const std::string& firmware_url, std::function<void(int progress, size_t speed)> callback) {
    ESP_LOGI(TAG, "Downloading firmware");
    esp_ota_handle_t update_handle = 0;
    auto update_partition = esp_ota_get_next_update_partition(NULL);
    if (update_partition == NULL) {
        ESP_LOGE(TAG, "Failed to get update partition");
        return false;
    }

    ESP_LOGI(TAG, "Writing to partition %s at offset 0x%lx", update_partition->label, update_partition->address);
    bool writing = false;

    auto network = Board::GetInstance().GetNetwork();
    auto http = network->CreateHttp(0);
    if (auto opened = http->Open("GET", firmware_url); !opened) {
        ESP_LOGE(TAG, "Failed to open HTTP connection: %s", opened.error().ToString().c_str());
        return false;
    }

    auto status_code = http->GetStatusCode();
    if (!status_code) {
        ESP_LOGE(TAG, "Failed to read HTTP status: %s", status_code.error().ToString().c_str());
        return false;
    }
    if (*status_code != 200) {
        ESP_LOGE(TAG, "Failed to get firmware, status code: %d", *status_code);
        return false;
    }

    size_t content_length = http->GetBodyLength();
    if (content_length < sizeof(esp_image_header_t) + sizeof(esp_image_segment_header_t) + sizeof(esp_app_desc_t) ||
        content_length > update_partition->size) {
        ESP_LOGE(TAG, "Invalid update size: %u", content_length);
        return false;
    }

    OtaResume reader(content_length, http->GetResponseHeader("ETag"), http->GetResponseHeader("Accept-Ranges"));

    constexpr size_t PAGE_SIZE = 4096;
    char* buffer = (char*)heap_caps_malloc(PAGE_SIZE, MALLOC_CAP_INTERNAL);
    if (buffer == nullptr) {
        ESP_LOGE(TAG, "Failed to allocate buffer");
        return false;
    }

    size_t buffer_offset = 0;  // Current data size in buffer
    size_t total_read = 0, recent_read = 0;
    auto last_calc_time = esp_timer_get_time();
    while (true) {
        int n = reader.Read(http, firmware_url, buffer + buffer_offset, PAGE_SIZE - buffer_offset, [&](int attempt) {
            ESP_LOGW(TAG, "Resuming OTA at %u/%u, attempt %d", total_read, content_length, attempt);
            vTaskDelay(pdMS_TO_TICKS(1000 << (attempt - 1)));
            return network->CreateHttp(0);
        });
        if (n < 0) {
            ESP_LOGE(TAG, "Incomplete firmware: %u/%u", total_read, content_length);
            if (writing) esp_ota_abort(update_handle);
            heap_caps_free(buffer);
            return false;
        }

        // Calculate speed and progress every second
        recent_read += n;
        total_read += n;
        buffer_offset += n;
        if (esp_timer_get_time() - last_calc_time >= 1000000 || n == 0) {
            size_t progress = total_read * 100 / content_length;
            ESP_LOGI(TAG, "Progress: %u%% (%u/%u), Speed: %uB/s", progress, total_read, content_length, recent_read);
            if (callback) {
                callback(progress, recent_read);
            }
            last_calc_time = esp_timer_get_time();
            recent_read = 0;
        }

        // Write to flash when buffer is full (4KB) or it's the last chunk
        bool is_last_chunk = (n == 0);
        if (buffer_offset == PAGE_SIZE || (is_last_chunk && buffer_offset > 0)) {
            if (!writing) {
                if (static_cast<uint8_t>(buffer[0]) != ESP_IMAGE_HEADER_MAGIC ||
                    esp_ota_begin(update_partition, OTA_WITH_SEQUENTIAL_WRITES, &update_handle) != ESP_OK) {
                    ESP_LOGE(TAG, "Invalid firmware header or unavailable OTA partition");
                    heap_caps_free(buffer);
                    return false;
                }
                writing = true;
            }
            auto err = esp_ota_write(update_handle, buffer, buffer_offset);
            if (err != ESP_OK) {
                ESP_LOGE(TAG, "Failed to write OTA data: %s", esp_err_to_name(err));
                esp_ota_abort(update_handle);
                heap_caps_free(buffer);
                return false;
            }

            buffer_offset = 0;
        }

        if (is_last_chunk) {
            break;
        }
    }
    http->Close();
    heap_caps_free(buffer);

    esp_err_t err = esp_ota_end(update_handle);
    if (err != ESP_OK) {
        if (err == ESP_ERR_OTA_VALIDATE_FAILED) {
            ESP_LOGE(TAG, "Image validation failed, image is corrupted");
        } else {
            ESP_LOGE(TAG, "Failed to end OTA: %s", esp_err_to_name(err));
        }
        return false;
    }

    err = esp_ota_set_boot_partition(update_partition);
    if (err != ESP_OK) {
        ESP_LOGE(TAG, "Failed to set boot partition: %s", esp_err_to_name(err));
        return false;
    }

    ESP_LOGI(TAG, "Firmware upgrade successful");
    return true;
}

bool Ota::StartUpgrade(std::function<void(int progress, size_t speed)> callback) {
    return Upgrade(firmware_url_, callback);
}


// Versions are compared as dot-separated decimal numbers. Parsing must never throw: exceptions are
// disabled in this project, so a malformed string from the server would otherwise terminate the
// firmware instead of being reported as an error.
std::expected<std::vector<int>, std::string> Ota::ParseVersion(const std::string& version) {
    std::vector<int> version_numbers;
    size_t start = 0;

    while (true) {
        size_t end = version.find('.', start);
        std::string segment =
            version.substr(start, end == std::string::npos ? std::string::npos : end - start);

        int value = 0;
        auto [ptr, ec] = std::from_chars(segment.data(), segment.data() + segment.size(), value);
        if (segment.empty() || ec != std::errc() || ptr != segment.data() + segment.size()) {
            return std::unexpected("invalid version segment \"" + segment + "\"");
        }
        version_numbers.push_back(value);

        if (end == std::string::npos) {
            return version_numbers;
        }
        start = end + 1;
    }
}

bool Ota::IsNewVersionAvailable(const std::string& currentVersion, const std::string& newVersion) {
    auto current = ParseVersion(currentVersion);
    if (!current) {
        ESP_LOGW(TAG, "Cannot parse current version \"%s\": %s", currentVersion.c_str(),
                 current.error().c_str());
        return false;
    }

    auto newer = ParseVersion(newVersion);
    if (!newer) {
        // Never report an update we cannot compare, otherwise a malformed version string would
        // trigger a firmware downgrade or an endless upgrade loop.
        ESP_LOGW(TAG, "Ignoring firmware version \"%s\": %s", newVersion.c_str(),
                 newer.error().c_str());
        return false;
    }

    for (size_t i = 0; i < std::min(current->size(), newer->size()); ++i) {
        if ((*newer)[i] > (*current)[i]) {
            return true;
        } else if ((*newer)[i] < (*current)[i]) {
            return false;
        }
    }

    return newer->size() > current->size();
}

std::string Ota::GetActivationPayload() {
    if (!has_serial_number_) {
        return "{}";
    }

    std::string hmac_hex;
#ifdef SOC_HMAC_SUPPORTED
    uint8_t hmac_result[32]; // SHA-256 输出为32字节
    
    // 使用Key0计算HMAC
    esp_err_t ret = esp_hmac_calculate(HMAC_KEY0, (uint8_t*)activation_challenge_.data(), activation_challenge_.size(), hmac_result);
    if (ret != ESP_OK) {
        ESP_LOGE(TAG, "HMAC calculation failed: %s", esp_err_to_name(ret));
        return "{}";
    }

    for (size_t i = 0; i < sizeof(hmac_result); i++) {
        char buffer[3];
        sprintf(buffer, "%02x", hmac_result[i]);
        hmac_hex += buffer;
    }
#endif

    cJSON *payload = cJSON_CreateObject();
    cJSON_AddStringToObject(payload, "algorithm", "hmac-sha256");
    cJSON_AddStringToObject(payload, "serial_number", serial_number_.c_str());
    cJSON_AddStringToObject(payload, "challenge", activation_challenge_.c_str());
    cJSON_AddStringToObject(payload, "hmac", hmac_hex.c_str());
    auto json_str = cJSON_PrintUnformatted(payload);
    std::string json(json_str);
    cJSON_free(json_str);
    cJSON_Delete(payload);

    ESP_LOGI(TAG, "Activation payload: %s", json.c_str());
    return json;
}

esp_err_t Ota::Activate() {
    if (!has_activation_challenge_) {
        ESP_LOGW(TAG, "No activation challenge found");
        return ESP_FAIL;
    }

    std::string url = GetCheckVersionUrl();
    if (url.empty() || !IsValidUrl(url)) {
        ESP_LOGE(TAG, "Activation URL is not properly set");
        return ESP_ERR_INVALID_ARG;
    }
    if (url.back() != '/') {
        url += "/activate";
    } else {
        url += "activate";
    }

    auto http = SetupHttp();

    std::string data = GetActivationPayload();
    http->SetContent(std::move(data));

    if (auto opened = http->Open("POST", url); !opened) {
        ESP_LOGE(TAG, "Failed to open HTTP connection: %s", opened.error().ToString().c_str());
        return ESP_FAIL;
    }

    auto status_code = http->GetStatusCode();
    if (!status_code) {
        ESP_LOGE(TAG, "Failed to read HTTP status: %s", status_code.error().ToString().c_str());
        return ESP_FAIL;
    }
    if (*status_code == 202) {
        return ESP_ERR_TIMEOUT;
    }
    if (*status_code != 200) {
        ESP_LOGE(TAG, "Failed to activate, code: %d, body: %s", *status_code, http->ReadAll().c_str());
        return ESP_FAIL;
    }

    ESP_LOGI(TAG, "Activation successful");
    return ESP_OK;
}
