# lancam

Lancam is a lightweight Go application that allows you to stream a physical webcam from one Linux machine (Server) to a virtual video device on another Linux machine (Client) over your local network (LAN).

This is particularly useful for using a high-quality USB webcam connected to a headless server or a Raspberry Pi as a webcam input for your main desktop computer.

## Installation

### Option 1: Install via Go
If you have Go installed, you can install the binary directly:

```bash
go install github.com/felipemarinho97/lancam@latest
```

### Option 2: Build from Source
```bash
git clone https://github.com/felipemarinho97/lancam.git
cd lancam
go build -o lancam main.go
```

### Option 3: Download Binary
You can download the latest pre-compiled binary for your architecture from the [GitHub Releases](https://github.com/felipemarinho97/lancam/releases) page.

```bash
# Example for Linux amd64
wget https://github.com/felipemarinho97/lancam/releases/latest/download/lancam_linux_amd64 -O lancam
chmod +x lancam
```

## Prerequisites

### Client Side: v4l2loopback
On the client machine (where you want to view the video), you need `v4l2loopback` installed to create a virtual video device.

```bash
# Install on Debian/Ubuntu
sudo apt install v4l2loopback-dkms
```

## Usage

### 1. Start the Server (Camera Source)
Run this on the machine with the physical webcam connected.

```bash
# Syntax: lancam -mode server -device <path-to-camera> -addr <listen-address>

# Example: Listen on port 9000 and use /dev/video0
lancam -mode server -device /dev/video0 -addr :9000 -w 1280 -h 720
```

### 2. Start the Client (Virtual Camera)
Run this on the machine where you want to use the webcam (e.g., for Zoom, OBS).

First, load the kernel module to create the virtual device:
```bash
# Unload if exists
sudo modprobe -r v4l2loopback

# Load with specific capabilities (exclusive_caps=1 is needed for Chrome/WebRTC)
sudo modprobe v4l2loopback video_nr=4 card_label="LAN Camera" exclusive_caps=1
```

Then connect the client:

```bash
# Option A: Auto-discovery (easiest)
lancam -mode client -device /dev/video4 -discover

# Option B: Manual connection
lancam -mode client -device /dev/video4 -addr 192.168.1.X:9000
```