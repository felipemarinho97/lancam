package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"
	"unsafe"

	"github.com/blackjack/webcam"
	"golang.org/x/sys/unix"
)

// V4L2 Constants
const (
	V4L2_BUF_TYPE_VIDEO_OUTPUT = 2
	V4L2_FIELD_NONE            = 0
	V4L2_PIX_FMT_MJPEG         = 0x47504A4D // 'M', 'J', 'P', 'G'
	
	// VIDIOC_S_FMT = _IOWR('V', 5, struct v4l2_format)
	// Size of v4l2_format is 204 bytes.
	// _IOWR(type, nr, size) = ((type) << 8 | (nr) | ((size) << 16) | _IOC_READ | _IOC_WRITE)
	// _IOC_READ=2, _IOC_WRITE=1 -> 3
	// 0xC0000000 | (204 << 16) | ('V' << 8) | 5
	// 0xC0000000 | 0x00CC0000  | 0x00005600 | 0x00000005
	// 0xC0CC5605
	VIDIOC_S_FMT = 0xC0CC5605
)

// StreamHeader is sent by the server upon connection
type StreamHeader struct {
	Width  uint32 `json:"width"`
	Height uint32 `json:"height"`
	Format uint32 `json:"format"`
}

func main() {
	mode := flag.String("mode", "", "Mode: 'server' or 'client'")
	device := flag.String("device", "/dev/video0", "Path to V4L2 device (Server: input cam, Client: loopback)")
	addr := flag.String("addr", "0.0.0.0:9000", "Address to listen on (server) or connect to (client)")
	width := flag.Int("w", 1280, "Width (Server only request)")
	height := flag.Int("h", 720, "Height (Server only request)")
	discovery := flag.Bool("discover", false, "Enable auto-discovery (Client only)")

	flag.Parse()

	if *mode == "server" {
		runServer(*device, *addr, *width, *height)
	} else if *mode == "client" {
		runClient(*device, *addr, *discovery)
	} else {
		fmt.Println("Please specify -mode server or -mode client")
		flag.PrintDefaults()
	}
}

// ==========================================
// SERVER SIDE
// ==========================================

type Broadcaster struct {
	clients map[chan []byte]bool
	lock    sync.Mutex
}

func NewBroadcaster() *Broadcaster {
	return &Broadcaster{
		clients: make(map[chan []byte]bool),
	}
}

func (b *Broadcaster) Register() chan []byte {
	c := make(chan []byte, 10) // Buffer a few frames
	b.lock.Lock()
	b.clients[c] = true
	b.lock.Unlock()
	return c
}

func (b *Broadcaster) Unregister(c chan []byte) {
	b.lock.Lock()
	delete(b.clients, c)
	close(c)
	b.lock.Unlock()
}

func (b *Broadcaster) Broadcast(frame []byte) {
	b.lock.Lock()
	defer b.lock.Unlock()
	for c := range b.clients {
		select {
		case c <- frame:
		default:
			// Client is too slow, drop frame to avoid blocking others
		}
	}
}

func runServer(devPath string, addr string, reqW, reqH int) {
	cam, err := webcam.Open(devPath)
	if err != nil {
		log.Fatalf("Failed to open camera: %v", err)
	}
	defer cam.Close()

	// Select MJPEG format if available, else fallback
	formatDesc := cam.GetSupportedFormats()
	var format webcam.PixelFormat
	var formatName string
	
	// Prefer MJPEG
	for f, s := range formatDesc {
		if s == "Motion-JPEG" {
			format = f
			formatName = s
			break
		}
	}
	if format == 0 {
		for f, s := range formatDesc {
			format = f
			formatName = s
			break
		}
	}

	f, w, h, err := cam.SetImageFormat(format, uint32(reqW), uint32(reqH))
	if err != nil {
		log.Fatalf("SetImageFormat failed: %v", err)
	}
	log.Printf("Camera configured: %s %dx%d (%s)", devPath, w, h, formatName)

	err = cam.StartStreaming()
	if err != nil {
		log.Fatalf("StartStreaming failed: %v", err)
	}
	defer cam.StopStreaming()

	broadcaster := NewBroadcaster()

	// Start Capture Loop
	go func() {
		for {
			err := cam.WaitForFrame(5)
			if err != nil {
				if _, ok := err.(*webcam.Timeout); ok {
					continue
				}
				log.Printf("Camera error: %v", err)
				time.Sleep(time.Second)
				continue
			}

			frame, err := cam.ReadFrame()
			if err != nil || len(frame) == 0 {
				continue
			}

			// Make a copy of the frame because the library reuses the buffer
			frameCopy := make([]byte, len(frame))
			copy(frameCopy, frame)
			broadcaster.Broadcast(frameCopy)
		}
	}()

	// Discovery Broadcaster
	go func() {
		bAddr, _ := net.ResolveUDPAddr("udp", "255.255.255.255:9999")
		conn, err := net.DialUDP("udp", nil, bAddr)
		if err != nil {
			return
		}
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
	log.Printf("Server listening on %s", addr)

	// Prepare Header
	header := StreamHeader{
		Width:  w,
		Height: h,
		Format: uint32(f),
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			continue
		}
		go handleConnection(conn, broadcaster, header)
	}
}

func handleConnection(conn net.Conn, b *Broadcaster, header StreamHeader) {
	defer conn.Close()
	log.Printf("Client connected: %s", conn.RemoteAddr())

	// 1. Send Header
	jsonHeader, _ := json.Marshal(header)
	// Send size of header first (uint32)
	lenBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(lenBuf, uint32(len(jsonHeader)))
	if _, err := conn.Write(lenBuf); err != nil {
		return
	}
	if _, err := conn.Write(jsonHeader); err != nil {
		return
	}

	// 2. Register and Stream
	ch := b.Register()
	defer b.Unregister(ch)

	for frame := range ch {
		// Send Frame Length
		binary.BigEndian.PutUint32(lenBuf, uint32(len(frame)))
		if _, err := conn.Write(lenBuf); err != nil {
			return
		}
		// Send Frame Data
		if _, err := conn.Write(frame); err != nil {
			return
		}
	}
}

// ==========================================
// CLIENT SIDE
// ==========================================

func runClient(devPath string, manualAddr string, useDiscovery bool) {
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

	log.Printf("Connecting to %s...", targetAddr)
	conn, err := net.Dial("tcp", targetAddr)
	if err != nil {
		log.Fatalf("Dial failed: %v", err)
	}
	defer conn.Close()

	// 1. Read Header
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(conn, lenBuf); err != nil {
		log.Fatalf("Failed to read header length: %v", err)
	}
	headerLen := binary.BigEndian.Uint32(lenBuf)
	headerBuf := make([]byte, headerLen)
	if _, err := io.ReadFull(conn, headerBuf); err != nil {
		log.Fatalf("Failed to read header: %v", err)
	}

	var header StreamHeader
	if err := json.Unmarshal(headerBuf, &header); err != nil {
		log.Fatalf("Invalid header: %v", err)
	}
	log.Printf("Server stream: %dx%d Format:0x%X", header.Width, header.Height, header.Format)

	// 2. Configure Loopback
	log.Printf("Opening loopback device %s...", devPath)
	videoOut, err := os.OpenFile(devPath, os.O_RDWR, 0666)
	if err != nil {
		log.Fatalf("Failed to open loopback device: %v", err)
	}
	defer videoOut.Close()

	if err := setFormat(videoOut.Fd(), header.Width, header.Height, header.Format); err != nil {
		log.Printf("Warning: Failed to set format: %v", err)
	} else {
		log.Println("Loopback device configured successfully.")
	}

	// 3. Stream Loop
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

// setFormat uses pure Go syscalls to configure the v4l2loopback device
func setFormat(fd uintptr, width, height, format uint32) error {
	// v4l2_format struct
	// Type (4 bytes)
	// Union (200 bytes)
	data := make([]byte, 204)
	
	// Set Type = V4L2_BUF_TYPE_VIDEO_OUTPUT (2)
	binary.LittleEndian.PutUint32(data[0:4], V4L2_BUF_TYPE_VIDEO_OUTPUT)

	// Set Pix Format in the union (starts at offset 4)
	// Width (4)
	binary.LittleEndian.PutUint32(data[4:8], width)
	// Height (4)
	binary.LittleEndian.PutUint32(data[8:12], height)
	// PixelFormat (4)
	binary.LittleEndian.PutUint32(data[12:16], format)
	// Field (4) - V4L2_FIELD_NONE
	binary.LittleEndian.PutUint32(data[16:20], V4L2_FIELD_NONE)
	// BytesPerLine (4) - 0
	// SizeImage (4) - 0 (calculated by driver)
	// ... rest are 0

	_, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		fd,
		uintptr(VIDIOC_S_FMT),
		uintptr(unsafe.Pointer(&data[0])),
	)

	if errno != 0 {
		return errno
	}
	return nil
}