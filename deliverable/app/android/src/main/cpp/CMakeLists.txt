cmake_minimum_required(VERSION 3.22.1)
project(most_jni C CXX)

# MOST_CORE_DIR is passed by Gradle: deliverable/build/core-android (see scripts/build-core-android.sh).
add_library(most SHARED IMPORTED)
set_target_properties(most PROPERTIES IMPORTED_LOCATION ${MOST_CORE_DIR}/jniLibs/${ANDROID_ABI}/libmost.so)

add_library(most_jni SHARED most_jni.c)
target_include_directories(most_jni PRIVATE ${MOST_CORE_DIR}/include)
target_link_libraries(most_jni most log)
target_link_options(most_jni PRIVATE "-Wl,-z,max-page-size=16384")

# whisper.cpp for on-device voice-note transcription (apps.md "On-device language tools"). The
# pinned release (deps.lock) is downloaded once, checked against its SHA-256, into
# MOST_THIRD_PARTY_DIR (deliverable/build/third_party), so a Gradle clean does not fetch it again.
set(WHISPER_TAG 1.9.5)
set(WHISPER_SHA256 ff1a9053feb509ff9d7729703355541ae9690073a6b1c40eb692c962e0dc1720)
set(WHISPER_DIR ${MOST_THIRD_PARTY_DIR}/whisper.cpp-${WHISPER_TAG})
if(NOT EXISTS ${WHISPER_DIR}/CMakeLists.txt)
    file(MAKE_DIRECTORY ${MOST_THIRD_PARTY_DIR})
    set(archive ${MOST_THIRD_PARTY_DIR}/whisper.cpp-${WHISPER_TAG}.tar.gz)
    file(DOWNLOAD https://github.com/ggml-org/whisper.cpp/archive/refs/tags/v${WHISPER_TAG}.tar.gz ${archive}
        EXPECTED_HASH SHA256=${WHISPER_SHA256} STATUS status)
    list(GET status 0 code)
    if(NOT code EQUAL 0)
        message(FATAL_ERROR "whisper.cpp download failed: ${status}")
    endif()
    file(ARCHIVE_EXTRACT INPUT ${archive} DESTINATION ${MOST_THIRD_PARTY_DIR})
endif()

# Debug APKs too get optimized speech code; unoptimized ggml is far too slow to be usable.
string(APPEND CMAKE_C_FLAGS_DEBUG " -O3")
string(APPEND CMAKE_CXX_FLAGS_DEBUG " -O3")
set(BUILD_SHARED_LIBS OFF CACHE BOOL "" FORCE)
set(WHISPER_BUILD_TESTS OFF CACHE BOOL "" FORCE)
set(WHISPER_BUILD_EXAMPLES OFF CACHE BOOL "" FORCE)
set(WHISPER_BUILD_SERVER OFF CACHE BOOL "" FORCE)
set(WHISPER_ALL_WARNINGS OFF CACHE BOOL "" FORCE)
set(GGML_NATIVE OFF CACHE BOOL "" FORCE)
set(GGML_OPENMP OFF CACHE BOOL "" FORCE)
set(GGML_CPU_ARM_ARCH "armv8.2-a+dotprod+fp16" CACHE STRING "" FORCE)
add_subdirectory(${WHISPER_DIR} whisper EXCLUDE_FROM_ALL)

add_library(most_whisper SHARED whisper_jni.c)
target_link_libraries(most_whisper whisper log)
target_compile_options(most_whisper PRIVATE -ffunction-sections -fdata-sections)
target_link_options(most_whisper PRIVATE "-Wl,-z,max-page-size=16384" "-Wl,--gc-sections" "-Wl,--exclude-libs,ALL")
