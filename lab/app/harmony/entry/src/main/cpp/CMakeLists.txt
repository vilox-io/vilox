cmake_minimum_required(VERSION 3.19)
project(labgrpc LANGUAGES C CXX)
include(Dependencies.cmake)
set(GRPC_NOTICES "")
foreach(library curl nghttp2)
    file(READ "${CMAKE_CURRENT_SOURCE_DIR}/licenses/${library}.txt" license_text)
    string(APPEND GRPC_NOTICES "\n${library}\n${license_text}\n")
endforeach()
file(READ "${openssl_SOURCE}/LICENSE.txt" license_text)
string(APPEND GRPC_NOTICES "\nOpenSSL\n${license_text}\n")
configure_file(ThirdPartyNotices.h.in ThirdPartyNotices.h @ONLY)
add_library(labgrpc SHARED lab_grpc_transport.cpp)
add_dependencies(labgrpc grpc_dependencies)
target_compile_features(labgrpc PRIVATE cxx_std_17)
target_include_directories(labgrpc PRIVATE "${GRPC_DEPS_PREFIX}/include" "${CMAKE_CURRENT_BINARY_DIR}")
# The official CMake toolchain still passes an unused --gcc-toolchain to Clang.
target_compile_options(labgrpc PRIVATE -Wall -Wextra -Werror -Wno-unused-command-line-argument)
target_compile_options(labgrpc PRIVATE -fvisibility=hidden -ffunction-sections -fdata-sections)
target_link_options(labgrpc PRIVATE -Wl,--exclude-libs,ALL -Wl,--gc-sections)
target_link_libraries(labgrpc PRIVATE
    "${GRPC_DEPS_PREFIX}/lib/libcurl.a"
    "${GRPC_DEPS_PREFIX}/lib/libnghttp2.a"
    "${GRPC_DEPS_PREFIX}/lib/libssl.a"
    "${GRPC_DEPS_PREFIX}/lib/libcrypto.a"
    libace_napi.z.so libnet_ssl.so)
