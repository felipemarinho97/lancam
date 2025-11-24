#!/bin/sh
set -e

# Detect OS
OS="$(uname -s)"
if [ "$OS" != "Linux" ]; then
    echo "Error: This script currently supports Linux only."
    exit 1
fi

# Detect Arch
ARCH="$(uname -m)"
case "$ARCH" in
    x86_64)
        ARCH="amd64"
        ;;
    aarch64)
        ARCH="arm64"
        ;;
    *)
        echo "Error: Unsupported architecture: $ARCH"
        exit 1
        ;;
esac

REPO="felipemarinho97/lancam"
BINARY="lancam"
DOWNLOAD_URL="https://github.com/$REPO/releases/latest/download/${BINARY}_linux_${ARCH}"

echo "Downloading $BINARY for linux/$ARCH..."

if command -v curl >/dev/null 2>&1; then
    curl -L "$DOWNLOAD_URL" -o "$BINARY"
elif command -v wget >/dev/null 2>&1; then
    wget "$DOWNLOAD_URL" -O "$BINARY"
else
    echo "Error: Neither curl nor wget found."
    exit 1
fi

chmod +x "$BINARY"

INSTALL_DIR="/usr/local/bin"
echo "Installing $BINARY to $INSTALL_DIR..."

if [ -w "$INSTALL_DIR" ]; then
    mv "$BINARY" "$INSTALL_DIR/$BINARY"
else
    echo "Sudo permissions required to install to $INSTALL_DIR"
    if command -v sudo >/dev/null 2>&1; then
        sudo mv "$BINARY" "$INSTALL_DIR/$BINARY"
    else
        echo "Error: Cannot write to $INSTALL_DIR and sudo is not available."
        echo "The binary is currently in the current directory."
        exit 1
    fi
fi

echo "Installation complete! You can now run '$BINARY' from anywhere."
