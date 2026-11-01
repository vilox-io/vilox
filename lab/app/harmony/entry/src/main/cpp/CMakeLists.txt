cmake_minimum_required(VERSION 3.5)
project(labgrpc)
add_library(labgrpc SHARED lab_grpc_headers.cpp)
target_compile_features(labgrpc PRIVATE cxx_std_17)
# The official CMake toolchain still passes an unused --gcc-toolchain to Clang.
target_compile_options(labgrpc PRIVATE -Wall -Wextra -Werror -Wno-unused-command-line-argument)
target_link_libraries(labgrpc PUBLIC libace_napi.z.so libdl.so)
