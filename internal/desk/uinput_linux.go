package desk

import (
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
)

// uinput is one virtual input device, made through the legacy uinput_user_dev
// write so it works on every kernel KDE runs on.
type uinput struct {
	mu sync.Mutex
	f  *os.File
}

const (
	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiSetRelBit  = 0x40045566
	uiSetAbsBit  = 0x40045567
	uiSetPropBit = 0x4004556e
	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502

	evSyn, evKey, evRel, evAbs = 0, 1, 2, 3
	relHWheel, relWheel        = 6, 8
	absX, absY                 = 0, 1
	propPointer                = 0
	busVirtual                 = 6
)

func ioctl(f *os.File, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, arg); e != 0 {
		return e
	}
	return nil
}

// create opens /dev/uinput, lets setup enable bits, then writes the device
// description (absMax is the top of both absolute axes, 0 for none).
func create(name string, product uint16, absMax int32, setup func(f *os.File) error) (*uinput, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("打不开 /dev/uinput (真实输入要跑 hxoad 的用户在 input 组): %v", err)
	}
	if err := setup(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("设置 uinput 设备: %v", err)
	}
	dev := make([]byte, 80+8+4+4*64*4) // struct uinput_user_dev
	copy(dev[:79], name)
	binary.LittleEndian.PutUint16(dev[80:], busVirtual)
	binary.LittleEndian.PutUint16(dev[82:], 0x4878) // "Hx"
	binary.LittleEndian.PutUint16(dev[84:], product)
	binary.LittleEndian.PutUint16(dev[86:], 1)
	if absMax > 0 {
		binary.LittleEndian.PutUint32(dev[92+4*absX:], uint32(absMax))
		binary.LittleEndian.PutUint32(dev[92+4*absY:], uint32(absMax))
	}
	if _, err := f.Write(dev); err != nil {
		f.Close()
		return nil, fmt.Errorf("写 uinput 设备描述: %v", err)
	}
	if err := ioctl(f, uiDevCreate, 0); err != nil {
		f.Close()
		return nil, fmt.Errorf("建 uinput 设备: %v", err)
	}
	return &uinput{f: f}, nil
}

// newPointer is an absolute pointer like a VM tablet: libinput maps its axes
// onto the whole desktop, so a move lands exactly with no acceleration.
func newPointer(name string, max int32) (*uinput, error) {
	return create(name, 1, max, func(f *os.File) error {
		for _, b := range []uintptr{evKey, evRel, evAbs} {
			if err := ioctl(f, uiSetEvBit, b); err != nil {
				return err
			}
		}
		for _, b := range []Button{Left, Right, Middle} {
			if err := ioctl(f, uiSetKeyBit, uintptr(b)); err != nil {
				return err
			}
		}
		for _, r := range []uintptr{relWheel, relHWheel} {
			if err := ioctl(f, uiSetRelBit, r); err != nil {
				return err
			}
		}
		for _, a := range []uintptr{absX, absY} {
			if err := ioctl(f, uiSetAbsBit, a); err != nil {
				return err
			}
		}
		return ioctl(f, uiSetPropBit, propPointer)
	})
}

// newKeyboard is a keyboard with every ordinary key.
func newKeyboard(name string) (*uinput, error) {
	return create(name, 2, 0, func(f *os.File) error {
		if err := ioctl(f, uiSetEvBit, evKey); err != nil {
			return err
		}
		for code := uintptr(1); code < 0xf8; code++ {
			if err := ioctl(f, uiSetKeyBit, code); err != nil {
				return err
			}
		}
		return nil
	})
}

// send writes events followed by a SYN_REPORT.
func (u *uinput) send(evs ...[3]int32) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.f == nil {
		return fmt.Errorf("uinput 设备已关闭")
	}
	buf := make([]byte, 0, 24*(len(evs)+1))
	now := time.Now()
	for _, e := range append(evs, [3]int32{evSyn, 0, 0}) {
		b := make([]byte, 24) // struct input_event on 64-bit
		binary.LittleEndian.PutUint64(b[0:], uint64(now.Unix()))
		binary.LittleEndian.PutUint64(b[8:], uint64(now.Nanosecond()/1000))
		binary.LittleEndian.PutUint16(b[16:], uint16(e[0]))
		binary.LittleEndian.PutUint16(b[18:], uint16(e[1]))
		binary.LittleEndian.PutUint32(b[20:], uint32(e[2]))
		buf = append(buf, b...)
	}
	_, err := u.f.Write(buf)
	return err
}

func (u *uinput) abs(x, y int32) error {
	return u.send([3]int32{evAbs, absX, x}, [3]int32{evAbs, absY, y})
}

func (u *uinput) key(code uint16, down bool) error {
	v := int32(0)
	if down {
		v = 1
	}
	return u.send([3]int32{evKey, int32(code), v})
}

func (u *uinput) wheel(h, v int) error {
	var evs [][3]int32
	if v != 0 {
		evs = append(evs, [3]int32{evRel, relWheel, int32(v)})
	}
	if h != 0 {
		evs = append(evs, [3]int32{evRel, relHWheel, int32(h)})
	}
	if len(evs) == 0 {
		return nil
	}
	return u.send(evs...)
}

func (u *uinput) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.f != nil {
		ioctl(u.f, uiDevDestroy, 0)
		u.f.Close()
		u.f = nil
	}
}
