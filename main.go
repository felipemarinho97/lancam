package main

/*
#include <linux/videodev2.h>
#include <sys/ioctl.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// Helper to set the format on the loopback device
// We use V4L2_BUF_TYPE_VIDEO_OUTPUT because we are *writing* to the loopback
int set_format(int fd, int width, int height) {
    struct v4l2_format fmt = {0};
    fmt.type = V4L2_BUF_TYPE_VIDEO_OUTPUT; 
    fmt.fmt.pix.width = width;
    fmt.fmt.pix.height = height;
    fmt.fmt.pix.pixelformat = V4L2_PIX_FMT_MJPEG; // The magic 4 bytes 'MJPG'
    fmt.fmt.pix.field = V4L2_FIELD_NONE;

    if (ioctl(fd, VIDIOC_S_FMT, &fmt) < 0) {
        return -1;
    }
    return 0;
}
*/
import "C"

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"time"

	"github.com/blackjack/webcam"
)

func main() {
	mode := flag.String("mode", "", "Mode: 'server' or 'client'")
	device := flag.String("device", "/dev/video0", "Path to V4L2 device (Server: input cam, Client: loopback)")
	addr := flag.String("addr", "0.0.0.0:9000", "Address to listen on (server) or connect to (client)")
	width := flag.Int("w", 1280, "Width")
	height := flag.Int("h", 720, "Height")
	discovery := flag.Bool("discover", false, "Enable auto-discovery (Client only)")

	flag.Parse()

	if *mode == "server" {
		runServer(*device, *addr, *width, *height)
	} else if *mode == "client" {
		runClient(*device, *addr, *width, *height, *discovery)
	} else {
		fmt.Println("Please specify -mode server or -mode client")
		flag.PrintDefaults()
	}
}

// ==========================================
// SERVER SIDE 
// ==========================================

func runServer(devPath string, addr string, w, h int) {
	cam, err := webcam.Open(devPath)
	if err != nil {
		log.Fatalf("Failed to open camera: %v", err)
	}
	defer cam.Close()

	// Select MJPEG format
	formatDesc := cam.GetSupportedFormats()
	var format webcam.PixelFormat
	for f, s := range formatDesc {
		if s == "Motion-JPEG" {
			format = f
			break
		}
	}
	// Fallback if no MJPEG found (though unlikely for webcams)
	if format == 0 {
		for f := range formatDesc {
			format = f
			break
		}
	}

	_, _, _, err = cam.SetImageFormat(format, uint32(w), uint32(h))
	if err != nil {
		log.Fatalf("SetImageFormat failed: %v", err)
	}

	err = cam.StartStreaming()
	if err != nil {
		log.Fatalf("StartStreaming failed: %v", err)
	}
	defer cam.StopStreaming()

	log.Printf("Camera %s capturing at %dx%d via %s", devPath, w, h, addr)

	// Discovery Broadcaster
	go func() {
		bAddr, _ := net.ResolveUDPAddr("udp", "255.255.255.255:9999")
		conn, err := net.DialUDP("udp", nil, bAddr)
		if err != nil { return }
		defer conn.Close()
		_, p, _ := net.SplitHostPort(addr)
		for {
			conn.Write([]byte("CAM_SERVER_AT:" + p))
			time.Sleep(2 * time.Second)
		}
	}()

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("Listen failed: %v", err)
	}

	for {
		conn, err := listener.Accept()
		if err != nil { continue }
		go handleConnection(conn, cam)
	}
}

func handleConnection(conn net.Conn, cam *webcam.Webcam) {
	defer conn.Close()
	lenBuf := make([]byte, 4)

	for {
		err := cam.WaitForFrame(5)
		if err != nil {
			if _, ok := err.(*webcam.Timeout); ok { continue }
			return
		}

		frame, err := cam.ReadFrame()
		if err != nil || len(frame) == 0 { continue }

		binary.BigEndian.PutUint32(lenBuf, uint32(len(frame)))
		
		if _, err := conn.Write(lenBuf); err != nil { return }
		if _, err := conn.Write(frame); err != nil { return }
	}
}

// ==========================================
// CLIENT SIDE
// ==========================================

func runClient(devPath string, manualAddr string, width, height int, useDiscovery bool) {
	var targetAddr = manualAddr

	if useDiscovery {
		log.Println("Listening for camera server...")
		addr, _ := net.ResolveUDPAddr("udp", ":9999")
		conn, err := net.ListenUDP("udp", addr)
		if err == nil {
			buf := make([]byte, 1024)
			conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			n, remoteAddr, err := conn.ReadFromUDP(buf)
			if err == nil {
				msg := string(buf[:n])
				if len(msg) > 14 && msg[:13] == "CAM_SERVER_AT" {
					targetAddr = fmt.Sprintf("%s:%s", remoteAddr.IP.String(), msg[14:])
					log.Printf("Discovered server at %s", targetAddr)
				}
			}
			conn.Close()
		}
	}

	log.Printf("Opening loopback device %s...", devPath)
	videoOut, err := os.OpenFile(devPath, os.O_RDWR, 0666)
	if err != nil {
		log.Fatalf("Failed to open loopback device: %v", err)
	}
	defer videoOut.Close()

	// --- CGo IOCTL Call ---
	// This sets the format to MJPEG / Width / Height using C headers.
	log.Printf("Configuring Loopback format (MJPEG %dx%d)...", width, height)
	res := C.set_format(C.int(videoOut.Fd()), C.int(width), C.int(height))
	if res < 0 {
		log.Printf("Warning: C.set_format failed. Proceeding, but you might get 'Invalid Argument' errors.")
		log.Printf("Ensure modprobe v4l2loopback exclusive_caps=1 was run.")
	} else {
		log.Println("Format configured successfully.")
	}

	log.Printf("Connecting to %s...", targetAddr)
	conn, err := net.Dial("tcp", targetAddr)
	if err != nil {
		log.Fatalf("Dial failed: %v", err)
	}
	defer conn.Close()

	lenBuf := make([]byte, 4)
	frameBuffer := make([]byte, 1024*1024) // 1MB buffer

	for {
		// Read Length
		if _, err := io.ReadFull(conn, lenBuf); err != nil {
			log.Println("Disconnected")
			break
		}
		frameLen := binary.BigEndian.Uint32(lenBuf)

		if frameLen > uint32(len(frameBuffer)) {
			frameBuffer = make([]byte, frameLen)
		}

		// Read Data
		if _, err := io.ReadFull(conn, frameBuffer[:frameLen]); err != nil {
			break
		}

		// Write to Virtual Device
		if _, err := videoOut.Write(frameBuffer[:frameLen]); err != nil {
			log.Printf("Write error: %v", err)
			time.Sleep(100 * time.Millisecond)
		}
	}
}
