include(ExternalProject)

# Archives and read-only sources are shared by both ABI builds. Build products
# stay in the native build directory; no SDK files are copied into the project.
get_filename_component(_repository "${CMAKE_CURRENT_LIST_DIR}/../../../../../.." ABSOLUTE)
set(VILOX_GRPC_DEPENDENCY_CACHE "${_repository}/.checks/harmony-grpc-dependencies" CACHE PATH
    "Shared cache for the pinned Lab gRPC transport sources")
file(MAKE_DIRECTORY "${VILOX_GRPC_DEPENDENCY_CACHE}")

function(grpc_source name version extension tag hash)
    file(LOCK "${VILOX_GRPC_DEPENDENCY_CACHE}/sources.lock" GUARD FUNCTION TIMEOUT 300)
    set(archive "${VILOX_GRPC_DEPENDENCY_CACHE}/downloads/${name}-${version}.${extension}")
    set(source "${VILOX_GRPC_DEPENDENCY_CACHE}/sources/${name}-${version}")
    file(MAKE_DIRECTORY "${VILOX_GRPC_DEPENDENCY_CACHE}/downloads"
        "${VILOX_GRPC_DEPENDENCY_CACHE}/sources")
    if(NOT EXISTS "${archive}")
        file(DOWNLOAD "https://github.com/${name}/${name}/releases/download/${tag}/${name}-${version}.${extension}"
            "${archive}" EXPECTED_HASH "SHA256=${hash}" TLS_VERIFY ON)
    endif()
    file(SHA256 "${archive}" actual_hash)
    if(NOT actual_hash STREQUAL hash)
        message(FATAL_ERROR "Pinned ${name} archive hash mismatch: ${archive}")
    endif()
    if(NOT EXISTS "${source}")
        execute_process(COMMAND "${CMAKE_COMMAND}" -E tar xf "${archive}"
            WORKING_DIRECTORY "${VILOX_GRPC_DEPENDENCY_CACHE}/sources"
            COMMAND_ERROR_IS_FATAL ANY)
    endif()
    set(${name}_SOURCE "${source}" PARENT_SCOPE)
endfunction()

file(READ "${CMAKE_CURRENT_LIST_DIR}/dependencies.lock.json" dependency_lock)
string(JSON dependency_count LENGTH "${dependency_lock}")
math(EXPR last_dependency "${dependency_count} - 1")
foreach(index RANGE ${last_dependency})
    foreach(field name version extension tag sha256)
        string(JSON ${field} GET "${dependency_lock}" ${index} ${field})
    endforeach()
    grpc_source("${name}" "${version}" "${extension}" "${tag}" "${sha256}")
endforeach()

set(GRPC_DEPS_PREFIX "${CMAKE_CURRENT_BINARY_DIR}/dependencies/install")
file(MAKE_DIRECTORY "${GRPC_DEPS_PREFIX}/include")
file(REAL_PATH "${OHOS_SDK_NATIVE}" grpc_sdk_native)
set(common_cmake
    "-DCMAKE_TOOLCHAIN_FILE=${grpc_sdk_native}/build/cmake/ohos.toolchain.cmake"
    "-DOHOS_SDK_NATIVE=${grpc_sdk_native}" "-DOHOS_ARCH=${OHOS_ARCH}"
    -DCMAKE_BUILD_TYPE=Release -DCMAKE_POSITION_INDEPENDENT_CODE=ON
    "-DCMAKE_INSTALL_PREFIX=${GRPC_DEPS_PREFIX}"
    -DCMAKE_INSTALL_LIBDIR=lib -DBUILD_SHARED_LIBS=OFF -DBUILD_STATIC_LIBS=ON
    -DBUILD_TESTING=OFF)
# Portable C dependencies use the base OHOS toolchain, without the parent
# Harmony wrapper's extra app headers. Preserve the parent's SDK/API target.
if(DEFINED OHOS_COMPATIBLE_SDK_VERSION)
    list(APPEND common_cmake "-DOHOS_COMPATIBLE_SDK_VERSION=${OHOS_COMPATIBLE_SDK_VERSION}")
endif()
ExternalProject_Add(grpc_nghttp2
    SOURCE_DIR "${nghttp2_SOURCE}"
    BINARY_DIR "${CMAKE_CURRENT_BINARY_DIR}/dependencies/nghttp2"
    DOWNLOAD_COMMAND ""
    CMAKE_ARGS ${common_cmake} -DENABLE_LIB_ONLY=ON -DENABLE_DOC=OFF -DENABLE_FAILMALLOC=OFF
    BUILD_COMMAND "${CMAKE_COMMAND}" --build <BINARY_DIR> --parallel 4
    BUILD_BYPRODUCTS "${GRPC_DEPS_PREFIX}/lib/libnghttp2.a"
    LOG_CONFIGURE ON LOG_BUILD ON LOG_INSTALL ON)

find_package(Perl REQUIRED)
find_program(GRPC_MAKE NAMES gmake make REQUIRED)
if(OHOS_ARCH STREQUAL "arm64-v8a")
    set(openssl_target linux-aarch64)
    set(openssl_triple aarch64-linux-ohos)
elseif(OHOS_ARCH STREQUAL "x86_64")
    set(openssl_target linux-x86_64)
    set(openssl_triple x86_64-linux-ohos)
else()
    message(FATAL_ERROR "Unsupported Lab gRPC ABI: ${OHOS_ARCH}")
endif()
set(openssl_flags "--target=${openssl_triple} --sysroot=${grpc_sdk_native}/sysroot")
ExternalProject_Add(grpc_openssl
    SOURCE_DIR "${openssl_SOURCE}"
    BINARY_DIR "${CMAKE_CURRENT_BINARY_DIR}/dependencies/openssl"
    DOWNLOAD_COMMAND ""
    CONFIGURE_COMMAND "${CMAKE_COMMAND}" -E env
        "CC=${grpc_sdk_native}/llvm/bin/clang"
        "AR=${grpc_sdk_native}/llvm/bin/llvm-ar"
        "RANLIB=${grpc_sdk_native}/llvm/bin/llvm-ranlib"
        "CFLAGS=${openssl_flags} -D__MUSL__ -fPIC -O2 -ffunction-sections -fdata-sections"
        "LDFLAGS=${openssl_flags}"
        "${PERL_EXECUTABLE}" <SOURCE_DIR>/Configure "${openssl_target}"
        no-shared no-tests no-apps no-docs no-module no-legacy no-engine
        "--prefix=${GRPC_DEPS_PREFIX}" --libdir=lib
    BUILD_COMMAND "${GRPC_MAKE}" -j4 build_libs
    INSTALL_COMMAND "${GRPC_MAKE}" install_dev
    BUILD_BYPRODUCTS "${GRPC_DEPS_PREFIX}/lib/libssl.a" "${GRPC_DEPS_PREFIX}/lib/libcrypto.a"
    LOG_CONFIGURE ON LOG_BUILD ON LOG_INSTALL ON)

# Restrict the client to HTTP(S), with no discovery of host libraries or roots.
ExternalProject_Add(grpc_curl
    DEPENDS grpc_nghttp2 grpc_openssl
    SOURCE_DIR "${curl_SOURCE}"
    BINARY_DIR "${CMAKE_CURRENT_BINARY_DIR}/dependencies/curl"
    DOWNLOAD_COMMAND ""
    CMAKE_ARGS ${common_cmake}
        -DBUILD_CURL_EXE=OFF -DBUILD_LIBCURL_DOCS=OFF -DBUILD_MISC_DOCS=OFF -DBUILD_EXAMPLES=OFF
        -DCURL_USE_PKGCONFIG=OFF -DCURL_USE_LIBPSL=OFF -DCURL_USE_LIBIDN2=OFF
        -DCURL_USE_LIBSSH2=OFF -DCURL_USE_LIBSSH=OFF -DCURL_USE_GSSAPI=OFF
        -DCURL_ZLIB=OFF -DCURL_BROTLI=OFF -DCURL_ZSTD=OFF
        -DUSE_NGHTTP2=ON -DUSE_NGTCP2=OFF -DUSE_QUICHE=OFF -DUSE_OPENSSL_QUIC=OFF
        "-DNGHTTP2_INCLUDE_DIR=${GRPC_DEPS_PREFIX}/include"
        "-DNGHTTP2_LIBRARY=${GRPC_DEPS_PREFIX}/lib/libnghttp2.a"
        -DCURL_ENABLE_SSL=ON -DCURL_USE_OPENSSL=ON -DOPENSSL_USE_STATIC_LIBS=ON
        "-DOPENSSL_ROOT_DIR=${GRPC_DEPS_PREFIX}"
        "-DOPENSSL_INCLUDE_DIR=${GRPC_DEPS_PREFIX}/include"
        "-DOPENSSL_SSL_LIBRARY=${GRPC_DEPS_PREFIX}/lib/libssl.a"
        "-DOPENSSL_CRYPTO_LIBRARY=${GRPC_DEPS_PREFIX}/lib/libcrypto.a"
        -DCURL_CA_BUNDLE=none -DCURL_CA_PATH=none -DCURL_CA_FALLBACK=OFF
        -DCURL_DISABLE_DICT=ON -DCURL_DISABLE_FILE=ON -DCURL_DISABLE_FTP=ON
        -DCURL_DISABLE_GOPHER=ON -DCURL_DISABLE_IMAP=ON -DCURL_DISABLE_LDAP=ON
        -DCURL_DISABLE_LDAPS=ON -DCURL_DISABLE_MQTT=ON -DCURL_DISABLE_POP3=ON
        -DCURL_DISABLE_RTSP=ON -DCURL_DISABLE_IPFS=ON -DCURL_DISABLE_SMTP=ON
        -DCURL_DISABLE_TELNET=ON -DCURL_DISABLE_TFTP=ON -DCURL_DISABLE_WEBSOCKETS=ON
        -DCURL_DISABLE_COOKIES=ON -DCURL_DISABLE_ALTSVC=ON -DCURL_DISABLE_HSTS=ON
        -DCURL_DISABLE_NETRC=ON -DCURL_DISABLE_DOH=ON
    BUILD_COMMAND "${CMAKE_COMMAND}" --build <BINARY_DIR> --parallel 4
    BUILD_BYPRODUCTS "${GRPC_DEPS_PREFIX}/lib/libcurl.a"
    LOG_CONFIGURE ON LOG_BUILD ON LOG_INSTALL ON)

add_custom_target(grpc_dependencies DEPENDS grpc_curl)
