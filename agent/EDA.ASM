; ============================================================================
;  EDA.COM - Easy DOS Agent, resident part (TSR)
;
;  Lets a program on a modern PC (and through it an AI agent) see and use a
;  DOS machine over Ethernet. The TSR talks to the packet driver directly and
;  carries its own tiny ARP / IPv4 / UDP code, so no TCP/IP stack is needed and
;  it stays small enough for an 8088 XT.
;
;  Build:  nasm -f bin EDA.ASM -o EDA.COM
;
;  Copyright (C) 2026 Daniel Szentmiklosi
;  This program is free software: you can redistribute it and/or modify it
;  under the terms of the GNU General Public License version 3 or later.
;  See LICENSE in the repository root.
; ============================================================================

        cpu     8086
        org     100h

MUXID     equ   0E7h            ; INT 2Fh multiplex id
VER_MAJ   equ   0
VER_MIN   equ   4
PROTO     equ   1               ; protocol version in every packet
RXMAX     equ   1518
MAXPEEK   equ   1400            ; largest PEEK in one reply
MAXKEYS   equ   32              ; largest KEYS request
DEFPORT   equ   6510            ; UDP port
STACKSZ   equ   512             ; also for the XMS driver (screenshot key)
BEACON_TICKS equ 18
SQSIZE    equ   128             ; scan code queue, power of two, < 256
FEEDMAX   equ   24              ; scan codes fed per timer tick at most
MQSIZE    equ   64              ; mouse byte queue, power of two
MFEEDMAX  equ   24              ; mouse bytes fed per timer tick at most
HOLDMAX   equ   90              ; ticks a file request may wait for DOS (5 s)
MAXLIST   equ   60              ; directory entries per reply
MAXPATH   equ   128
VH_IP     equ   0ED01h          ; virtual handles given to other programs
VH_ARP    equ   0ED02h
VH_ALL    equ   0ED03h          ; a program that takes all types (mTCP)             ; call-home beacon about once a second

start:  jmp     init

; ----------------------------------------------------------------------------
;  Resident data (offsets are fixed: the uninstaller reads them from the
;  resident copy, which is the same program)
; ----------------------------------------------------------------------------
sig       db    'EDA1'
ready     db    0               ; 1 = accept packets
rx_state  db    0               ; 0 free, 1 driver is filling, 2 full
rx_age    db    0               ; ticks spent in state 1
busy      db    0               ; 1 = timer handler is processing
rx_len    dw    0
req_len   dw    0               ; length of the request payload
old08     dd    0
old2f     dd    0
inst09    dd    0               ; INT 9 when the agent was loaded (BIOS, KEYB)
ov_saved9 dd    0               ; INT 9 of the program under the chat window
h_ip      dw    0
h_arp     dw    0
mymac     times 6 db 0
myip      times 4 db 0
myport    dw    0               ; network byte order
ipid      dw    0
dosver    dw    0               ; AL=major AH=minor of INT 21h/30h
rxcount   dw    0
drops     dw    0
txcount   dw    0
namelen   db    5
myname    db    'DOSPC'
          times 11 db 0
r_mac     times 6 db 0          ; requester, replies go here
r_ip      times 4 db 0
r_port    dw    0
save_ss   dw    0
save_sp   dw    0
host_mode db    0               ; 1 = /HOST given: call home with beacons
beacon_due db   0
has_kbc   db    0               ; 1 = AT keyboard controller: SCAN can inject
nosti     db    1               ; requests run with interrupts off (DOS extenders)
imr_save  dw    0               ; PIC masks while a frame is sent
cpu386    db    0               ; 1 = 386 or newer: keep 32-bit registers, FS, GS
old67     dd    0               ; INT 67h (EMS/VCPI), 0 = not hooked
hold      dw    0               ; ticks to keep quiet: a DOS extender is starting
HOLDTICKS equ   182             ; 10 seconds
holdcool  dw    0               ; ticks until a new hold may start
HOLDCOOL  equ   1092            ; 60 seconds without such calls before a new hold
n1687     dw    0               ; times DPMI INT 2Fh AX=1687h was called
nde01     dw    0               ; times VCPI INT 67h AX=DE01h was called
sq_head   db    0               ; scan code queue (ring of SQSIZE bytes)
sq_tail   db    0
sq        times SQSIZE db 0
mq_head   db    0               ; mouse queue: PS/2 packet bytes for the 8042
mq_tail   db    0
mq        times MQSIZE db 0
indos_ptr dd    0               ; InDOS flag (ErrorMode is the byte before it)
in13      db    0               ; inside INT 13h (BIOS disk)
in28      db    0               ; working from INT 28h (DOS idle at the prompt)
keep_rx   db    0               ; 1 = request waits for DOS, keep the frame
hold_ticks db   0               ; 1 = a file request is waiting
hold_start dw   0               ; BIOS tick when it started waiting
has_files db    0               ; DOS 3.10 or newer: file operations allowed
req_ptr   dw    0               ; start of the request payload
fl_skip   dw    0
FHIDLE    equ   18              ; ticks before a kept file is closed (1 s)
fh        dw    0FFFFh          ; file kept open between requests, FFFFh = none
fh_mode   db    0               ; 8 = read, 9 = write (the operation)
fh_idle   db    0               ; ticks left until it is closed
fh_due    db    0               ; 1 = close it as soon as DOS may be called
fh_path   times MAXPATH db 0
SHOTHDR   equ   1024            ; screenshot key: header + VGA state, then memory
shot_kb   dw    0               ; XMS kept for it (KB), 0 = off
shot_h    dw    0               ; its XMS handle
shot_cnt  dw    0               ; pictures taken
shot_req  db    0               ; 1 = PrtSc pressed, take one at the next tick
shot_beep db    0               ; ticks until the speaker is turned off
sv_gc     db    0,0,0,0         ; GC index, 4, 5, 9 during the copy
xms_ent   dd    0               ; XMS driver entry
old05     dd    0
xm_err    db    0
xmove:                          ; XMS move (function 0Bh)
xm_len    dd    0
xm_sh     dw    0
xm_so     dd    0
xm_dh     dw    0
xm_do     dd    0
fl_more   db    0
old13     dd    0
old28     dd    0
old23     dd    0
old24     dd    0
save_psp  dw    0
save_dta  dd    0
dta       times 44 db 0
have_hmac db    0               ; host MAC known (from ARP)
beacon_cnt db   1
host_ip   times 4 db 0
host_mac  times 6 db 0

; ----------------------------------------------------------------------------
;  Packet driver call. The INT number is patched at install time.
; ----------------------------------------------------------------------------
pktvec    db    60h             ; the packet driver's INT number
pkt_real  dd    0               ; the real packet driver (before our hook)
cl_ip     dd    0               ; receivers of other programs (0 = none)
cl_arp    dd    0
cl_all    dd    0               ; typelen 0: all types (this is how mTCP registers)
rclient   dd    0               ; receiver for the frame being delivered
rclient_h dw    0
rx_handle dw    0               ; driver handle the frame in rxbuf came in on
rmode     db    0               ; 0 none, 1 frame goes to rxbuf, 2 straight to a client
reboot_due db   0               ; ticks until the restart asked for with REBOOT
; mailbox between a DOS user (CHAT.COM, through INT 2Fh) and the AI (MSGGET/MSGPUT)
INMAX     equ   200
OUTMAX    equ   1000
in_id     db    0               ; number of the newest message from the DOS user
in_len    db    0
in_text   times INMAX db 0
out_len   dw    0               ; 0 = no reply waiting
out_text  times OUTMAX db 0
codepage  dw    0               ; active code page at install (INT 21h/6601h)
keyb      db    0               ; 1 = a keyboard driver (KEYB) is loaded
; overlay chat (both Shift keys)
OVW       equ   72              ; text width inside the window
ov_latch  db    0               ; both Shifts are down (wait for release)
ov_req    db    0               ; open the window on the next safe tick
ov_open   db    0
ov_wait   db    0               ; waiting for the answer
ov_seg    dw    0
ov_off    dw    0
ov_len    db    0               ; input line
ov_input  times INMAX db 0     ; up to 200 characters, the line scrolls
ov_lastl  db    0               ; last message sent, shown as "You: ..."
ov_last   times INMAX db 0
ov_ansl   dw    0               ; answer being shown (in out_text)
ov_row    db    0               ; drawing position
vga_misc  db    0               ; VGA state read: misc output register
vga_atci  db    0               ; ... attribute controller index as it was
vga_stat  dw    0               ; ... input status port (3DAh / 3BAh)
ov_stat   db    0FFh            ; status shown in the frame (0FFh = not drawn)
heard_at  dw    0               ; BIOS tick of the last MSGGET from the host
heard_yes db    0
in_taken  db    0               ; 1 = the host has the newest message
taken_seq dw    0               ; ... with this request (a retry gets it again)
LISTENT   equ   364             ; ticks (20 s): asked within this = listening
ov_col    db    0
scrsave   times 2000 dw 0       ; the 80x25 text screen under the window

pkt_call:                       ; call the real driver; DS and ES are kept
        push    ds              ; (driver_info returns its name in DS:SI,
        push    es              ; and some drivers are careless with ES)
        pushf
        call    far [cs:pkt_real]
        pop     es
        pop     ds
        ret

; ----------------------------------------------------------------------------
;  Packet driver sharing. EDA takes over the packet driver's interrupt and
;  looks like a packet driver itself, so mTCP programs (Easy Commander, FTP,
;  ...) can run while the agent is loaded: they get virtual handles for IP and
;  ARP, frames that are not for the agent go to them, ARP goes to both.
;  Everything else is passed to the real driver.
; ----------------------------------------------------------------------------
pktint:
        jmp     short .entry
        nop
        db      'PKT DRVR',0
.entry: cmp     ah,2
        je      .access
        cmp     ah,3
        je      .release
        cmp     ah,5                            ; terminate a virtual handle
        je      .release
.map:   cmp     bx,VH_IP                        ; virtual -> real handle
        je      .mip
        cmp     bx,VH_ALL
        jne     .m2
.mip:   mov     bx,[cs:h_ip]
        jmp     short .chain
.m2:    cmp     bx,VH_ARP
        jne     .chain
        mov     bx,[cs:h_arp]
.chain: jmp     far [cs:pkt_real]
.access:
        jcxz    .aall
        cmp     cx,2
        jne     .chain
        cmp     word [si],0008h                 ; IP
        je      .aip
        cmp     word [si],0608h                 ; ARP
        jne     .chain
        cmp     word [cs:cl_arp+2],0
        jne     .inuse
        mov     [cs:cl_arp],di
        mov     [cs:cl_arp+2],es
        mov     ax,VH_ARP
        jmp     short .ok
.aall:  cmp     word [cs:cl_all+2],0
        jne     .inuse
        mov     [cs:cl_all],di
        mov     [cs:cl_all+2],es
        mov     ax,VH_ALL
        jmp     short .ok
.aip:   cmp     word [cs:cl_ip+2],0
        jne     .inuse
        mov     [cs:cl_ip],di
        mov     [cs:cl_ip+2],es
        mov     ax,VH_IP
        jmp     short .ok
.release:
        cmp     bx,VH_IP
        jne     .r2
        mov     word [cs:cl_ip+2],0
        jmp     short .ok
.r2:    cmp     bx,VH_ARP
        jne     .r3
        mov     word [cs:cl_arp+2],0
        jmp     short .ok
.r3:    cmp     bx,VH_ALL
        jne     .map
        mov     word [cs:cl_all+2],0
.ok:    push    bp
        mov     bp,sp
        and     word [bp+6],0FFFEh              ; CF=0 in the caller's flags
        pop     bp
        iret
.inuse: mov     dh,10                           ; TYPE_INUSE
        push    bp
        mov     bp,sp
        or      word [bp+6],1                   ; CF=1
        pop     bp
        iret

; client_of: BX = real handle -> rclient, rclient_h of the program that
; registered the same type; CF=1 if there is none. Changes AX.
client_of:
        cmp     bx,[cs:h_ip]
        jne     .a
        cmp     word [cs:cl_ip+2],0
        je      .all
        mov     ax,[cs:cl_ip]
        mov     [cs:rclient],ax
        mov     ax,[cs:cl_ip+2]
        mov     [cs:rclient+2],ax
        mov     word [cs:rclient_h],VH_IP
        clc
        ret
.a:     cmp     bx,[cs:h_arp]
        jne     .none
        cmp     word [cs:cl_arp+2],0
        je      .all
        mov     ax,[cs:cl_arp]
        mov     [cs:rclient],ax
        mov     ax,[cs:cl_arp+2]
        mov     [cs:rclient+2],ax
        mov     word [cs:rclient_h],VH_ARP
        clc
        ret
.all:   cmp     word [cs:cl_all+2],0            ; a program for all types?
        je      .none
        mov     ax,[cs:cl_all]
        mov     [cs:rclient],ax
        mov     ax,[cs:cl_all+2]
        mov     [cs:rclient+2],ax
        mov     word [cs:rclient_h],VH_ALL
        clc
        ret
.none:  stc
        ret

; ----------------------------------------------------------------------------
;  Receiver upcall (far call from the packet driver, at interrupt time).
;  AX=0: CX = length, return ES:DI = buffer or 0:0 to drop.
;  AX=1: the frame has been copied into the buffer.
;  No work is done here; the timer handler processes the frame later.
; ----------------------------------------------------------------------------
receiver:
        or      ax,ax
        jnz     .copied
        mov     byte [cs:rmode],0
        cmp     byte [cs:ready],1
        jne     .drop
        cmp     word [cs:hold],0                ; a DOS extender is starting
        jne     .drop
        cmp     byte [cs:rx_state],0            ; our buffer busy: the frame
        jne     .direct                         ; can still go to a client
        cmp     cx,RXMAX
        ja      .direct
        cmp     cx,14
        jb      .drop
        mov     [cs:rx_len],cx
        mov     [cs:rx_handle],bx
        mov     byte [cs:rx_age],0
        mov     byte [cs:rx_state],1
        mov     byte [cs:rmode],1
        push    cs
        pop     es
        mov     di,rxbuf
        retf
.direct:
        call    client_of
        jc      .drop
        mov     byte [cs:rmode],2
        mov     bx,[cs:rclient_h]
        xor     ax,ax
        call    far [cs:rclient]                ; the client gives ES:DI
        mov     ax,es
        or      ax,di
        jnz     .dok
        mov     byte [cs:rmode],0
.dok:   retf
.drop:
        inc     word [cs:drops]
        xor     di,di
        mov     es,di
        retf
.copied:
        cmp     byte [cs:rmode],2
        jne     .mine
        mov     byte [cs:rmode],0
        mov     bx,[cs:rclient_h]
        jmp     far [cs:rclient]                ; AX=1, CX, DS:SI as given
.mine:  cmp     byte [cs:rmode],1
        jne     .r
        mov     byte [cs:rmode],0
        cmp     byte [cs:rx_state],1
        jne     .r
        push    ax
        push    bx
        push    cx
        push    dx
        push    si
        push    di
        push    bp
        push    ds
        push    es
        push    cs
        pop     ds
        cld
        call    classify                        ; AL bit 0: ours, bit 1: client's
        test    al,2
        jz      .keep
        push    ax
        call    forward_rx
        pop     ax
.keep:  test    al,1
        jz      .free
        mov     byte [rx_state],2
        inc     word [rxcount]
        jmp     short .pop
.free:  mov     byte [rx_state],0
.pop:   pop     es
        pop     ds
        pop     bp
        pop     di
        pop     si
        pop     dx
        pop     cx
        pop     bx
        pop     ax
.r:     retf

; classify the frame in rxbuf (DS=CS): AL = 1 for the agent only (UDP to our
; port), 3 for both (ARP), 2 for other programs only.
classify:
        mov     ax,[rxbuf+12]
        cmp     ax,0608h
        jne     .ip
        mov     al,3
        ret
.ip:    cmp     ax,0008h
        jne     .other
        cmp     word [rx_len],42
        jb      .other
        mov     bl,[rxbuf+14]
        and     bx,0Fh
        shl     bx,1
        shl     bx,1                            ; IP header length
        test    word [rxbuf+20],0FF3Fh          ; fragment
        jnz     .other
        cmp     byte [rxbuf+23],17
        jne     .other
        mov     ax,[bx+rxbuf+16]                ; UDP destination port
        cmp     ax,[myport]
        jne     .other
        mov     ax,[rxbuf+30]
        cmp     ax,[myip]
        jne     .bc
        mov     ax,[rxbuf+32]
        cmp     ax,[myip+2]
        je      .ours
.bc:    cmp     word [rxbuf],0FFFFh             ; or a broadcast
        jne     .other
        cmp     word [rxbuf+2],0FFFFh
        jne     .other
        cmp     word [rxbuf+4],0FFFFh
        jne     .other
.ours:  mov     al,1
        ret
.other: mov     al,2
        ret

; forward_rx: give the frame in rxbuf to the program that registered its
; type, the way a packet driver does (two upcalls). DS=CS.
forward_rx:
        mov     bx,[rx_handle]
        call    client_of
        jc      .r
        mov     cx,[rx_len]
        mov     bx,[rclient_h]
        xor     ax,ax
        call    far [rclient]
        mov     ax,es
        or      ax,di
        jz      .r
        push    es
        push    di
        push    cs
        pop     ds
        mov     si,rxbuf
        mov     cx,[rx_len]
        cld
        rep     movsb
        pop     si
        pop     ds                              ; DS:SI = the client's buffer
        mov     cx,[cs:rx_len]
        mov     bx,[cs:rclient_h]
        mov     ax,1
        call    far [cs:rclient]
        push    cs
        pop     ds
.r:     ret

; ----------------------------------------------------------------------------
;  INT 08h: chain to the old handler first, then process a waiting frame
;  if no other hardware interrupt (e.g. the network card's) is in service.
; ----------------------------------------------------------------------------
int08:
        pushf
        call    far [cs:old08]
        cmp     byte [cs:shot_beep],0           ; the screenshot beep ends
        je      .nobeep
        dec     byte [cs:shot_beep]
        jnz     .nobeep
        push    ax
        in      al,61h
        and     al,0FCh
        out     61h,al
        pop     ax
.nobeep:
        cmp     byte [cs:reboot_due],0
        je      .noboot
        dec     byte [cs:reboot_due]
        jnz     .noboot
        jmp     do_reboot
.noboot:
        cmp     word [cs:holdcool],0
        je      .cool
        dec     word [cs:holdcool]
.cool:  cmp     word [cs:hold],0                ; a DOS extender is starting:
        je      .nohold                         ; no network work until it runs
        dec     word [cs:hold]
        cmp     byte [cs:rx_state],2
        jne     .q
        mov     byte [cs:rx_state],0            ; drop what came meanwhile
.q:     iret
.nohold:
        push    ax
        xor     ah,ah                           ; AH = 1 if there is work
        cmp     word [cs:fh],0FFFFh             ; a kept file: close it after
        je      .nofh                           ; a second without requests
        cmp     byte [cs:fh_due],0
        jne     .fhw
        dec     byte [cs:fh_idle]
        jnz     .nofh
        mov     byte [cs:fh_due],1
.fhw:   mov     ah,1
.nofh:  cmp     byte [cs:shot_req],0            ; PrtSc: a picture to take
        je      .nosr
        mov     ah,1
.nosr:  cmp     byte [cs:rx_state],1
        jne     .nofill
        inc     byte [cs:rx_age]                ; driver never finished?
        cmp     byte [cs:rx_age],36
        jb      .beat
        mov     byte [cs:rx_state],0
        mov     byte [cs:rmode],0
.nofill:
        cmp     byte [cs:rx_state],2
        jne     .beat
        mov     ah,1
.beat:  cmp     byte [cs:host_mode],0           ; time for a beacon?
        je      .keys
        dec     byte [cs:beacon_cnt]
        jnz     .keys
        mov     byte [cs:beacon_cnt],BEACON_TICKS
        mov     byte [cs:beacon_due],1
        mov     ah,1
.keys:  mov     al,[cs:sq_head]                 ; scan codes waiting?
        cmp     al,[cs:sq_tail]
        je      .mou
        mov     ah,1
.mou:   mov     al,[cs:mq_head]                 ; mouse bytes waiting?
        cmp     al,[cs:mq_tail]
        je      .hot
        mov     ah,1
.hot:   cmp     byte [cs:ov_open],0             ; both Shift keys: chat window
        jne     .any
        push    ds
        push    bx
        mov     bx,40h
        mov     ds,bx
        mov     bl,[17h]
        and     bl,3
        cmp     bl,3
        pop     bx
        pop     ds
        jne     .rel
        cmp     byte [cs:ov_latch],0
        jne     .any
        mov     byte [cs:ov_latch],1
        mov     byte [cs:ov_req],1
        mov     ah,1
        jmp     short .any
.rel:   mov     byte [cs:ov_latch],0
.any:   cmp     byte [cs:ov_req],0              ; window still to open
        je      .any2
        mov     ah,1
.any2:  or      ah,ah
        pop     ax
        jz      .out
.full:
        cmp     byte [cs:busy],0
        jne     .out
        push    ax
        mov     al,0Bh                          ; OCW3: read ISR
        out     20h,al
        in      al,20h
        mov     ah,al
        mov     al,0Ah                          ; back to reading IRR
        out     20h,al
        or      ah,ah
        pop     ax
        jnz     .out
        mov     byte [cs:busy],1
        call    run_work
        mov     byte [cs:busy],0
.out:   iret

; run_work: call work on the agent's own stack, every register kept.
; Caller has set busy=1.
run_work:
        push    ax                              ; on the caller's stack
        cli
        mov     [cs:save_ss],ss
        mov     [cs:save_sp],sp
        mov     ax,cs
        mov     ss,ax
        mov     sp,stack_top
        push    bx
        push    cx
        push    dx
        push    si
        push    di
        push    bp
        push    ds
        push    es
        mov     ds,ax
        mov     es,ax
        cld
        cmp     byte [nosti],0                  ; /NOSTI: no nested interrupts
        jne     .w                              ; (DOS extenders)
        sti
.w:     call    work
        cli
        pop     es
        pop     ds
        pop     bp
        pop     di
        pop     si
        pop     dx
        pop     cx
        pop     bx
        mov     ss,[cs:save_ss]
        mov     sp,[cs:save_sp]
        pop     ax
        ret

; ----------------------------------------------------------------------------
;  INT 28h: DOS is idle (waiting for a key at the prompt). File requests that
;  wait for DOS can run here, as PRINT.COM does.
; ----------------------------------------------------------------------------
int28:
        pushf
        call    far [cs:old28]
        cmp     byte [cs:ov_req],0
        jne     .go
        cmp     byte [cs:rx_state],2
        jne     .out
.go:
        cmp     byte [cs:busy],0
        jne     .out
        mov     byte [cs:busy],1
        mov     byte [cs:in28],1
        call    run_work
        mov     byte [cs:in28],0
        mov     byte [cs:busy],0
.out:   iret

; ----------------------------------------------------------------------------
;  INT 13h: count BIOS disk calls, so the timer never calls DOS in the middle
;  of one (some programs call INT 13h directly).
; ----------------------------------------------------------------------------
int13:
        inc     byte [cs:in13]
        pushf
        call    far [cs:old13]
        pushf
        dec     byte [cs:in13]
        popf
        retf    2

; ----------------------------------------------------------------------------
;  INT 2Fh: installation check. AH=MUXID AL=0 -> AL=FFh BX='DA' ES=segment
; ----------------------------------------------------------------------------
int2f:
        cmp     ax,1687h                        ; DPMI: an extender is starting
        jne     .mux
        inc     word [cs:n1687]
        call    start_hold
.mux:   cmp     ah,MUXID
        jne     .chain
        cmp     al,1
        je      .put
        cmp     al,2
        je      .get
        cmp     al,3
        je      .lis
        cmp     al,0FEh
        je      .det
        or      al,al
        jnz     .chain
        mov     al,0FFh
        mov     bx,'DA'
        mov     cx,LAYOUT                       ; which build: data offsets
        push    cs
        pop     es
        iret
.chain: jmp     far [cs:old2f]
.det:   call    detach                          ; AL=FEh: take yourself out
        iret
.lis:   call    listening                       ; AL=3: is the AI listening?
        mov     al,0
        jnc     .l0
        inc     ax
.l0:    iret
.put:                                           ; DS:SI = message, CX = length
        push    cx
        push    si
        push    di
        push    es
        cmp     cx,INMAX
        jbe     .p1
        mov     cx,INMAX
.p1:    push    cs
        pop     es
        mov     di,in_text
        mov     [cs:in_len],cl
        cld
        rep     movsb
        mov     word [cs:out_len],0             ; an old reply is gone
        inc     byte [cs:in_id]
        mov     byte [cs:in_taken],0
        pop     es
        pop     di
        pop     si
        pop     cx
        xor     al,al
        iret
.get:                                           ; ES:DI = buffer (OUTMAX bytes)
        mov     cx,[cs:out_len]                 ; -> AL=1, CX = length if a reply came
        jcxz    .none
        push    si
        push    ds
        push    di
        push    cs
        pop     ds
        mov     si,out_text
        cld
        rep     movsb
        pop     di
        pop     ds
        pop     si
        mov     cx,[cs:out_len]
        mov     word [cs:out_len],0
        mov     al,1
        iret
.none:  xor     al,al
        iret

; ----------------------------------------------------------------------------
;  process: handle the frame in rxbuf (DS=ES=CS), then free the buffer
; ----------------------------------------------------------------------------
work:
        cmp     byte [rx_state],2
        jne     .c
        call    process
.c:     cmp     byte [fh_due],0                 ; a kept file to close
        je      .b
        call    dos_safe
        jc      .b
        call    dos_enter
        call    fh_close
        call    dos_leave
.b:     cmp     byte [beacon_due],0
        je      .k
        mov     byte [beacon_due],0
        call    beacon
.k:     cmp     byte [ov_req],0
        je      .f
        cmp     byte [in28],0                   ; from INT 28h (DOS idle): fine
        jne     .open
        les     bx,[indos_ptr]                  ; from the timer only when DOS is
        mov     al,[es:bx]                      ; not busy, so that file requests
        push    cs                              ; can run while the window is open
        pop     es
        or      al,al
        jnz     .f
.open:  mov     byte [ov_req],0
        call    overlay
.f:     cmp     byte [shot_req],0
        je      .g
        mov     byte [shot_req],0
        call    shoot
.g:     jmp     feed_keys

; ----------------------------------------------------------------------------
;  Overlay chat: a window over the text screen, opened with both Shift keys.
;  Runs from the timer on the agent's stack with interrupts on; the program
;  underneath waits, the network is still served. Keys are taken straight
;  from the BIOS buffer (already translated by KEYB), no BIOS video calls.
; ----------------------------------------------------------------------------
overlay:
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     al,[49h]                        ; video mode
        mov     bx,[4Ah]                        ; columns
        mov     cl,[84h]                        ; rows-1
        mov     dx,[4Eh]                        ; page offset
        pop     ds
        cmp     bx,80
        jne     .no
        cmp     cl,24
        je      .rows
        or      cl,cl
        jnz     .no
.rows:  mov     si,0B000h
        cmp     al,7
        je      .seg
        mov     si,0B800h
        cmp     al,2
        je      .seg
        cmp     al,3
        je      .seg
.no:    ret
.seg:   sti                                     ; the window needs the keyboard
        mov     [ov_seg],si
        mov     [ov_off],dx
        mov     byte [ov_open],1
        push    ds                              ; save the screen
        mov     ds,si
        mov     si,dx
        mov     di,scrsave
        mov     cx,2000
        cld
        rep     movsw
        pop     ds
        call    ov_kbd_own                      ; keys to the BIOS, not the program
        mov     ah,20h                          ; hide the hardware cursor (we draw
        call    ov_cursor                       ; our own), the program's would show
        mov     byte [ov_len],0
        cmp     word [out_len],0                ; an answer came while closed
        je      .draw
        call    ov_take
.draw:  call    ov_frame
        call    ov_body
        call    ov_inline
.loop:  cmp     byte [rx_state],2               ; keep serving the network
        jne     .b
        call    process
.b:     cmp     byte [beacon_due],0
        je      .k
        mov     byte [beacon_due],0
        call    beacon
.k:     call    feed_keys
        call    ov_status
        cmp     word [out_len],0                ; the answer is here
        je      .key
        call    ov_take
        call    ov_body
.key:   call    ov_getkey
        jz      .loop
        cmp     al,27
        je      .close
        cmp     al,13
        je      .enter
        cmp     al,8
        je      .bs
        cmp     al,32
        jb      .loop
        cmp     byte [ov_len],INMAX
        jae     .loop
        mov     bl,[ov_len]
        xor     bh,bh
        mov     [bx+ov_input],al
        inc     byte [ov_len]
        call    ov_inline
        jmp     short .loop
.bs:    cmp     byte [ov_len],0
        je      .loop
        dec     byte [ov_len]
        call    ov_inline
        jmp     short .loop
.enter: mov     cl,[ov_len]
        xor     ch,ch
        jcxz    .loop
        mov     si,ov_input                     ; into the mailbox
        mov     di,in_text
        mov     [in_len],cl
        push    cx
        rep     movsb
        pop     cx
        mov     si,ov_input                     ; and "You: ..."
        mov     di,ov_last
        mov     [ov_lastl],cl
        rep     movsb
        mov     word [out_len],0
        mov     word [ov_ansl],0
        inc     byte [in_id]
        mov     byte [in_taken],0
        mov     byte [ov_wait],1
        mov     byte [ov_len],0
        call    ov_body
        call    ov_inline
        jmp     .loop
.close: push    ds                              ; the cursor as the BIOS has it
        mov     ax,40h
        mov     ds,ax
        mov     ah,[61h]                        ; cursor start line
        pop     ds
        call    ov_cursor
        call    ov_kbd_back
        push    es                              ; put the screen back
        mov     es,[ov_seg]
        mov     di,[ov_off]
        mov     si,scrsave
        mov     cx,2000
        cld
        rep     movsw
        pop     es
        mov     byte [ov_open],0
        ret

; ----------------------------------------------------------------------------
;  A DOS extender is starting: it asks VCPI for the protected mode interface
;  (INT 67h AX=DE01h) or DPMI for the mode switch entry (INT 2Fh AX=1687h).
;  The network side keeps quiet for a while then: sending a reply while the
;  extender sets itself up crashed Pirates! Gold (X32) on a real 486.
; ----------------------------------------------------------------------------
int67:
        cmp     ax,0DE01h
        jne     .chain
        inc     word [cs:nde01]
        call    start_hold
.chain: jmp     far [cs:old67]

; Keep quiet while an extender starts - only at the start: some programs
; (Settlers II) ask again and again while they run, about 30 times a second,
; which kept the agent quiet for good. A new quiet time starts only after a
; minute without such calls.
start_hold:
        cmp     word [cs:holdcool],0
        jne     .r
        mov     word [cs:hold],HOLDTICKS
.r:     mov     word [cs:holdcool],HOLDCOOL
        ret

; ----------------------------------------------------------------------------
;  detach (INT 2Fh AX=E7FEh): the resident agent takes itself out, so EDA /U
;  of any later version can remove any version that has this call, whatever
;  its memory layout. STABLE INTERFACE - keep it as it is in every version.
;  Out: AL=0 done, ES = the agent's segment (PSP) for the caller to free
;       (INT 21h AH=49h); AL=1 another program hooked one of the agent's
;       interrupts after it; AL=2 a network program still uses the shared
;       packet driver; AL=3 busy (chat window open or a request running).
;  Called from a program (EDA /U), so DOS is not busy; DOS is called only to
;  close a file the agent still keeps open.
; ----------------------------------------------------------------------------
detach:
        push    ds
        push    si
        push    di
        push    bx
        push    cx
        push    dx
        push    cs
        pop     ds
        mov     al,3
        cmp     byte [busy],0
        jne     .out
        cmp     byte [ov_open],0
        jne     .out
        mov     al,2
        cmp     word [cl_ip+2],0
        jne     .out
        cmp     word [cl_arp+2],0
        jne     .out
        cmp     word [cl_all+2],0
        jne     .out
        xor     bx,bx                           ; still on top of every chain?
        mov     es,bx
        mov     al,1
        mov     bx,8*4
        call    .mine
        jne     .out
        mov     bx,13h*4
        call    .mine
        jne     .out
        mov     bx,28h*4
        call    .mine
        jne     .out
        mov     bx,2Fh*4
        call    .mine
        jne     .out
        cmp     word [old67+2],0                ; INT 67h too, if hooked
        je      .p0
        mov     bx,67h*4
        call    .mine
        jne     .out
.p0:    cmp     word [shot_kb],0                ; INT 05h with the screenshot key
        je      .p
        mov     bx,05h*4
        call    .mine
        jne     .out
.p:     mov     bl,[pktvec]
        xor     bh,bh
        shl     bx,1
        shl     bx,1
        call    .mine
        jne     .out
        mov     byte [ready],0                  ; no more frames
        cmp     word [fh],0FFFFh                ; a file still open: close it
        je      .nf                             ; (called from EDA /U, so DOS
        push    ax                              ; may be called here)
        mov     ah,51h
        int     21h
        push    bx
        mov     bx,cs
        mov     ah,50h
        int     21h
        call    fh_close
        pop     bx
        mov     ah,50h
        int     21h
        pop     ax
.nf:    mov     bx,[h_ip]                       ; give the driver back
        mov     ah,3                            ; release_type
        call    pkt_call
        mov     bx,[h_arp]
        mov     ah,3
        call    pkt_call
        xor     ax,ax
        mov     es,ax
        cli
        mov     si,old08
        mov     di,8*4
        call    .back
        mov     si,old13
        mov     di,13h*4
        call    .back
        mov     si,old28
        mov     di,28h*4
        call    .back
        mov     si,old2f
        mov     di,2Fh*4
        call    .back
        cmp     word [old67+2],0
        je      .p2
        mov     si,old67
        mov     di,67h*4
        call    .back
.p2:    cmp     word [shot_kb],0
        je      .p3
        mov     si,old05
        mov     di,05h*4
        call    .back
.p3:
        mov     si,pkt_real
        mov     bl,[pktvec]
        xor     bh,bh
        shl     bx,1
        shl     bx,1
        mov     di,bx
        call    .back
        sti
        cmp     word [shot_kb],0                ; give the XMS back
        je      .p4
        mov     dx,[shot_h]
        mov     ah,0Ah
        call    far [xms_ent]
        mov     word [shot_kb],0
.p4:    push    cs
        pop     es                              ; the segment to free
        xor     al,al
.out:   pop     dx
        pop     cx
        pop     bx
        pop     di
        pop     si
        pop     ds
        ret
.mine:  push    ax                              ; ES:BX vector, ZF=1 if it is ours
        mov     ax,cs
        cmp     [es:bx+2],ax
        pop     ax
        ret
.back:  mov     ax,[si]                         ; DS:SI old vector -> ES:DI
        mov     [es:di],ax
        mov     ax,[si+2]
        mov     [es:di+2],ax
        ret

; heard: the host asked for messages now. listening: CF=1 if it did lately.
heard:  push    ds
        push    ax
        mov     ax,40h
        mov     ds,ax
        mov     ax,[6Ch]
        mov     [cs:heard_at],ax
        mov     byte [cs:heard_yes],1
        pop     ax
        pop     ds
        ret
listening:
        push    ds
        push    ax
        cmp     byte [cs:heard_yes],0
        je      .no
        mov     ax,40h
        mov     ds,ax
        mov     ax,[6Ch]
        sub     ax,[cs:heard_at]
        cmp     ax,LISTENT
        jae     .no
        stc
        jmp     short .r
.no:    clc
.r:     pop     ax
        pop     ds
        ret

; ov_status: the bottom frame line, redrawn when the listening state changes
ov_status:
        call    listening
        mov     al,0
        adc     al,0
        cmp     al,[ov_stat]
        je      .same
        mov     [ov_stat],al
        push    ax
        mov     dh,OVBOT
        mov     al,0C8h
        mov     bl,0CDh
        mov     bh,0BCh
        call    ov_line
        mov     dh,OVBOT
        mov     dl,OVLEFT+2
        mov     si,ov_t_keys
        call    ov_str
        pop     ax
        mov     si,ov_t_on
        or      al,al
        jnz     .draw
        mov     si,ov_t_off
.draw:  mov     dh,OVBOT
        mov     dl,OVLEFT+30
        call    ov_str
.same:  ret

; ov_cursor: AH -> CRTC register 0Ah (cursor start; bit 5 = off), straight to
; the 6845 at the port the BIOS uses (no BIOS video calls).
ov_cursor:
        push    ds
        push    dx
        push    ax
        mov     dx,40h
        mov     ds,dx
        mov     dx,[63h]                        ; 3D4h or 3B4h
        mov     al,0Ah
        out     dx,al
        inc     dx
        pop     ax
        push    ax
        mov     al,ah
        out     dx,al
        pop     ax
        pop     dx
        pop     ds
        ret

; While the window is open the keyboard interrupt goes to the handler that was
; there when the agent was loaded (BIOS, with KEYB), so a program with its own
; INT 9 handler (EDIT, QBasic) neither takes the keys nor reacts to them.
ov_kbd_own:
        push    es
        xor     ax,ax
        mov     es,ax
        cli
        mov     ax,[es:9*4]
        mov     [ov_saved9],ax
        mov     ax,[es:9*4+2]
        mov     [ov_saved9+2],ax
        mov     ax,[inst09]
        mov     [es:9*4],ax
        mov     ax,[inst09+2]
        mov     [es:9*4+2],ax
        sti
        pop     es
        ret

; Give the program its handler back. It saw both Shift keys go down but not
; come up, so send it the releases through the keyboard controller.
ov_kbd_back:
        push    es
        xor     ax,ax
        mov     es,ax
        cli
        mov     ax,[es:9*4]                     ; only if nobody hooked it since
        cmp     ax,[inst09]
        jne     .skip
        mov     ax,[es:9*4+2]
        cmp     ax,[inst09+2]
        jne     .skip
        mov     ax,[ov_saved9]
        mov     [es:9*4],ax
        mov     ax,[ov_saved9+2]
        mov     [es:9*4+2],ax
.skip:  sti
        pop     es
        mov     ax,[ov_saved9]                  ; was it another program's handler?
        cmp     ax,[inst09]
        jne     .rel
        mov     ax,[ov_saved9+2]
        cmp     ax,[inst09+2]
        je      .ret
.rel:   cmp     byte [has_kbc],0
        je      .ret
        mov     al,0AAh                         ; left Shift up
        call    sq_add
        mov     al,0B6h                         ; right Shift up
        call    sq_add
.ret:   ret

sq_add:                                         ; AL: one scan code into the queue
        push    bx
        mov     bl,[sq_tail]
        mov     bh,bl
        inc     bh
        and     bh,SQSIZE-1
        cmp     bh,[sq_head]
        je      .full
        push    bx
        xor     bh,bh
        mov     [bx+sq],al
        pop     bx
        mov     [sq_tail],bh
.full:  pop     bx
        ret

; ov_take: show the answer that came (out_text), mark it read
ov_take:
        mov     ax,[out_len]
        mov     [ov_ansl],ax
        mov     word [out_len],0
        mov     byte [ov_wait],0
        ret

; ov_getkey: ZF=1 if no key, else AX = key from the BIOS buffer
ov_getkey:
        push    ds
        push    bx
        push    si
        mov     ax,40h
        mov     ds,ax
        mov     bx,[80h]                        ; buffer start/end (AT), or 1Eh/3Eh
        mov     si,[82h]
        cmp     bx,1Eh
        jb      .xt
        cmp     si,bx
        ja      .go
.xt:    mov     bx,1Eh
        mov     si,3Eh
.go:    cli
        mov     ax,[1Ah]                        ; head
        cmp     ax,[1Ch]
        je      .none
        push    di
        mov     di,ax
        mov     ax,[di]
        add     di,2
        cmp     di,si
        jb      .nw
        mov     di,bx
.nw:    mov     [1Ah],di
        pop     di
        sti
        or      sp,sp                           ; ZF=0: a key
        jmp     short .r
.none:  sti
        xor     ax,ax                           ; ZF=1
.r:     pop     si
        pop     bx
        pop     ds
        ret

; drawing: rows 2..22, columns 2..77, white on blue
OVATTR  equ     1Fh
OVTOP   equ     2
OVBOT   equ     22
OVLEFT  equ     2
OVRIGHT equ     77

ov_at:                                          ; DH=row DL=col -> ES:DI
        mov     es,[ov_seg]
        mov     al,dh
        mov     ah,80
        mul     ah
        xor     dh,dh
        add     ax,dx
        shl     ax,1
        add     ax,[ov_off]
        mov     di,ax
        ret

ov_line:                                        ; DH=row: left char AL, fill BL, right BH
        push    ax
        mov     dl,OVLEFT
        call    ov_at
        pop     ax
        mov     ah,OVATTR
        stosw
        mov     al,bl
        mov     cx,OVRIGHT-OVLEFT-1
        rep     stosw
        mov     al,bh
        stosw
        push    cs
        pop     es
        ret

ov_str:                                         ; DH=row DL=col, SI=0-terminated text
        call    ov_at
        mov     ah,OVATTR
.c:     lodsb
        or      al,al
        jz      .e
        stosw
        jmp     short .c
.e:     push    cs
        pop     es
        ret

ov_frame:
        mov     dh,OVTOP
        mov     al,0C9h
        mov     bl,0CDh
        mov     bh,0BBh
        call    ov_line
        mov     dh,OVTOP+1
.mid:   cmp     dh,OVBOT-2
        je      .sep
        push    dx
        mov     al,0BAh
        mov     bl,' '
        mov     bh,0BAh
        call    ov_line
        pop     dx
        inc     dh
        jmp     short .mid
.sep:   mov     al,0CCh
        mov     bl,0CDh
        mov     bh,0B9h
        call    ov_line
        mov     dh,OVBOT-1
        mov     al,0BAh
        mov     bl,' '
        mov     bh,0BAh
        call    ov_line
        mov     dh,OVBOT
        mov     al,0C8h
        mov     bl,0CDh
        mov     bh,0BCh
        call    ov_line
        mov     dh,OVTOP
        mov     dl,OVLEFT+2
        mov     si,ov_t_title
        call    ov_str
        mov     byte [ov_stat],0FFh             ; status line: drawn by ov_status
        jmp     ov_status

; ov_body: clear the text area, then "You: ..." and the answer (wrapped)
ov_body:
        mov     dh,OVTOP+1
.clr:   cmp     dh,OVBOT-2
        je      .txt
        push    dx
        mov     al,0BAh
        mov     bl,' '
        mov     bh,0BAh
        call    ov_line
        pop     dx
        inc     dh
        jmp     short .clr
.txt:   mov     byte [ov_row],OVTOP+1
        mov     byte [ov_col],0
        cmp     byte [ov_lastl],0
        jne     .you
        mov     si,ov_t_hint
        call    ov_puts
        ret
.you:   mov     si,ov_t_you
        call    ov_puts
        mov     si,ov_last
        mov     cl,[ov_lastl]
        xor     ch,ch
        call    ov_putn
        call    ov_nl
        call    ov_nl
        cmp     byte [ov_wait],0
        je      .ans
        mov     si,ov_t_wait
        call    ov_puts
        ret
.ans:   mov     si,out_text
        mov     cx,[ov_ansl]
        call    ov_putn
        ret

ov_puts:                                        ; SI = 0-terminated, wrapped
.c:     lodsb
        or      al,al
        jz      .e
        call    ov_putc
        jmp     short .c
.e:     ret

ov_putn:                                        ; SI, CX characters, wrapped
        jcxz    .e
.c:     lodsb
        push    cx
        call    ov_putc
        pop     cx
        loop    .c
.e:     ret

ov_nl:  mov     byte [ov_col],0
        inc     byte [ov_row]
        ret

ov_putc:                                        ; AL: one character (LF = new line)
        cmp     al,13
        je      .e
        cmp     al,10
        je      ov_nl
        cmp     byte [ov_row],OVBOT-2           ; the area is full
        jae     .e
        push    ax
        mov     dh,[ov_row]
        mov     dl,[ov_col]
        add     dl,OVLEFT+2
        call    ov_at
        pop     ax
        mov     ah,OVATTR
        stosw
        push    cs
        pop     es
        inc     byte [ov_col]
        cmp     byte [ov_col],OVW
        jb      .e
        call    ov_nl
.e:     ret

ov_inline:                                      ; the input line with a cursor block
        mov     dh,OVBOT-1
        mov     al,0BAh
        mov     bl,' '
        mov     bh,0BAh
        call    ov_line
        mov     dh,OVBOT-1
        mov     dl,OVLEFT+2
        call    ov_at
        mov     ah,OVATTR
        mov     al,'>'
        stosw
        mov     al,' '
        stosw
        mov     si,ov_input                     ; show the end of the line
        mov     cl,[ov_len]
        xor     ch,ch
        cmp     cx,OVW-3
        jbe     .show
        add     si,cx                           ; (not AX: AH holds the colour)
        sub     si,OVW-3
        mov     cx,OVW-3
.show:  jcxz    .cur
.c:     lodsb
        stosw
        loop    .c
.cur:   mov     al,0DBh                         ; full block as the cursor
        mov     ah,OVATTR
        stosw
        push    cs
        pop     es
        ret

ov_t_title db   ' Easy DOS Agent - chat with the AI ',0
ov_t_keys  db   ' Enter: send   Esc: close ',0
ov_t_hint  db   'Type a message for the AI on the PC and press Enter.',10
           db   'If the AI is not listening, ask it on the PC: "watch the DOS machine".',0
ov_t_on    db   ' AI is listening ',0
ov_t_off   db   ' AI is not listening ',0
ov_t_you   db   'You: ',0
ov_t_wait  db   'Waiting for the answer...',0

process:
        mov     ax,[rxbuf+12]
        cmp     ax,0608h                        ; ARP
        jne     .ip
        call    do_arp
        jmp     short .free
.ip:    cmp     ax,0008h                        ; IPv4
        jne     .free
        call    do_ip
.free:  cmp     byte [keep_rx],0
        jne     .keep
        mov     byte [rx_state],0
        ret
.keep:  mov     byte [keep_rx],0                ; try again later
        ret

; --- ARP: answer requests for our address -----------------------------------
do_arp:
        cmp     word [rx_len],42
        jb      .r
        cmp     word [rxbuf+16],0008h           ; ptype 0800
        jne     .r
        cmp     byte [host_mode],0              ; learn the host's MAC
        je      .req
        mov     si,rxbuf+28                     ; sender protocol address
        mov     di,host_ip
        mov     cx,2
        repe    cmpsw
        jne     .req
        mov     si,rxbuf+22
        mov     di,host_mac
        movsw
        movsw
        movsw
        mov     byte [have_hmac],1
.req:   cmp     word [rxbuf+20],0100h           ; oper 1 = request
        jne     .r
        mov     si,rxbuf+38                     ; target protocol address
        mov     di,myip
        mov     cx,2
        repe    cmpsw
        jne     .r
        mov     di,txbuf
        mov     si,rxbuf+22                     ; eth dst = sender hw addr
        movsw
        movsw
        movsw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     ax,0608h
        stosw
        mov     ax,0100h                        ; htype 1
        stosw
        mov     ax,0008h                        ; ptype 0800
        stosw
        mov     ax,0406h                        ; hlen 6, plen 4
        stosw
        mov     ax,0200h                        ; oper 2 = reply
        stosw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     si,myip
        movsw
        movsw
        mov     si,rxbuf+22
        movsw
        movsw
        movsw
        mov     si,rxbuf+28
        movsw
        movsw
        xor     ax,ax                           ; pad 42 -> 60
        mov     cx,9
        rep     stosw
        mov     cx,60
        call    pkt_send
.r:     ret

; --- IPv4 / UDP -------------------------------------------------------------
do_ip:
        cmp     word [rx_len],42
        jb      ip_ret
        mov     al,[rxbuf+14]
        mov     ah,al
        and     ah,0F0h
        cmp     ah,40h
        jne     ip_ret
        and     al,0Fh
        cmp     al,5
        jb      ip_ret
        mov     bl,al
        xor     bh,bh
        shl     bx,1
        shl     bx,1                            ; header length in bytes
        test    word [rxbuf+20],0FF3Fh          ; MF or fragment offset
        jnz     ip_ret
        cmp     byte [rxbuf+23],17              ; UDP
        jne     ip_ret
        mov     si,rxbuf+30                     ; destination address
        mov     di,myip
        mov     cx,2
        repe    cmpsw
        je      .forus
        cmp     word [rxbuf],0FFFFh             ; or link broadcast
        jne     ip_ret
        cmp     word [rxbuf+2],0FFFFh
        jne     ip_ret
        cmp     word [rxbuf+4],0FFFFh
        jne     ip_ret
.forus:
        lea     si,[bx+rxbuf+14]                ; UDP header
        mov     ax,[si+2]
        cmp     ax,[myport]
        jne     ip_ret
        mov     ax,[si+4]
        xchg    ah,al                           ; UDP length
        cmp     ax,8+6
        jb      ip_ret
        mov     dx,ax
        add     dx,bx
        add     dx,14
        cmp     dx,[rx_len]
        ja      ip_ret
        sub     ax,8
        mov     [req_len],ax
        mov     ax,[si]                         ; requester
        mov     [r_port],ax
        push    si
        mov     si,rxbuf+6
        mov     di,r_mac
        movsw
        movsw
        movsw
        mov     si,rxbuf+26
        movsw
        movsw
        pop     si
        add     si,8                            ; request payload
        mov     [req_ptr],si
        cmp     word [si],'ED'
        jne     ip_ret
        cmp     byte [si+2],PROTO
        jne     ip_ret
        mov     di,txbuf+42                     ; reply header
        mov     ax,'ED'
        stosw
        mov     al,PROTO
        stosb
        mov     al,[si+3]
        or      al,80h
        stosb
        mov     ax,[si+4]                       ; sequence number
        stosw
        mov     byte [di],0                     ; status OK
        mov     al,[si+3]
        add     si,6                            ; arguments
        mov     di,txbuf+49                     ; reply data
        cmp     al,1
        je      op_hello
        cmp     al,2
        je      op_video
        cmp     al,3
        je      op_peek
        cmp     al,4
        je      op_keys
        cmp     al,6
        je      op_scan
        cmp     al,13
        je      op_msgget
        cmp     al,14
        je      op_msgput
        cmp     al,15
        je      op_vga
        cmp     al,16
        je      op_mouse
        cmp     al,17
        je      op_snap
        cmp     al,7
        jb      .unk
        cmp     al,12
        ja      .unk
        jmp     op_file
.unk:   mov     byte [txbuf+48],1               ; unknown operation
reply:
        mov     cx,di
        sub     cx,txbuf+42
        call    send_udp
ip_ret: ret

bad_args:
        mov     byte [txbuf+48],2
        mov     di,txbuf+49
        jmp     reply

; HELLO: who are you
op_hello:
        call    hello_data
        jmp     reply

hello_data:                                     ; writes the HELLO data at DI
        mov     al,PROTO
        stosb
        mov     al,VER_MAJ
        stosb
        mov     al,VER_MIN
        stosb
        mov     ax,[dosver]
        stosw
        mov     al,[has_files]                  ; flags: bit 0 = call-home mode,
        shl     al,1                            ;        bit 1 = SCAN available,
        or      al,[has_kbc]                    ;        bit 2 = file operations,
        shl     al,1                            ;        bit 3 = mailbox (CHAT.COM),
        or      al,[host_mode]                  ;        bit 4 = KEYB loaded
        or      al,8
        cmp     byte [keyb],0
        je      .nk
        or      al,16
.nk:    cmp     word [shot_kb],0                ;        bit 5 = screenshot key
        je      .ns
        or      al,32
.ns:    stosb
        mov     ax,[rxcount]
        stosw
        mov     ax,[drops]
        stosw
        mov     ax,[txcount]
        stosw
        mov     cl,[namelen]
        xor     ch,ch
        mov     al,cl
        stosb
        mov     si,myname
        rep     movsb
        mov     ax,[codepage]                   ; after the name: code page
        stosw
        ret

; VIDEO: what the BIOS data area says about the screen
op_video:
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     al,[49h]                        ; mode
        stosb
        mov     ax,[4Ah]                        ; columns
        stosw
        mov     al,[84h]                        ; rows-1 (0 on old BIOSes)
        stosb
        mov     ax,[4Ch]                        ; page size
        stosw
        mov     ax,[4Eh]                        ; page offset
        stosw
        mov     bl,[62h]                        ; active page
        and     bl,7
        mov     al,bl
        stosb
        xor     bh,bh
        shl     bx,1
        mov     ax,[bx+50h]                     ; cursor col (lo), row (hi)
        stosw
        mov     ax,[63h]                        ; CRTC port: 3B4h mono, 3D4h colour
        stosw
        mov     ax,[60h]                        ; cursor shape
        stosw
        pop     ds
        jmp     reply

; PEEK seg off len: read memory below 1 MB
op_peek:
        cmp     word [req_len],6+6
        jb      bad_args
        mov     bx,[si]                         ; segment
        mov     dx,[si+2]                       ; offset
        mov     cx,[si+4]                       ; length
        cmp     cx,MAXPEEK
        ja      bad_args
        mov     ax,bx
        stosw
        mov     ax,dx
        stosw
        mov     ax,cx
        stosw
        push    ds
        mov     si,dx
        mov     ds,bx
        rep     movsb
        pop     ds
        jmp     reply

; ----------------------------------------------------------------------------
;  VGA (15): what a graphics screen needs to be read. Registers are only read;
;  every index register touched is put back, interrupts are off meanwhile.
;  VGA 0: state = BIOS mode, misc output, sequencer 0-4, graphics controller
;         0-8, CRTC 0-24, attribute controller 0-20, DAC 768 bytes
;  VGA 1, plane, offset, length[, bank]: bytes from A000:offset with the read
;         map set to plane (FFh: leave it, for chain-4 256-colour modes); read
;         mode 0; bank (SVGA, GC 9 on Cirrus/Paradise; FFh: leave it)
; ----------------------------------------------------------------------------
op_vga:
        cmp     word [req_len],6+1
        jb      bad_args
        cmp     byte [si],1
        je      vga_plane
        cmp     byte [si],0
        jne     bad_args
        call    vga_state
        jmp     reply

; vga_state: the VGA 0 reply (833 bytes) at DI
vga_state:
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     al,[49h]
        pop     ds
        stosb
        pushf
        cli
        mov     dx,3CCh                         ; misc output (read port)
        in      al,dx
        stosb
        mov     [vga_misc],al                   ; bit 0: CRTC at 3D4h
        mov     dx,3C4h                         ; sequencer 0-4
        mov     cx,5
        call    .regs
        mov     dx,3CEh                         ; graphics controller 0-8
        mov     cx,9
        call    .regs
        mov     dx,3B4h                         ; CRTC 0-24
        test    byte [vga_misc],1
        jz      .crt
        mov     dl,0D4h
.crt:   mov     cx,25
        call    .regs
        add     dl,6                            ; 3DAh / 3BAh: input status
        mov     [vga_stat],dx
        in      al,dx                           ; attribute flip-flop: index
        mov     dx,3C0h
        in      al,dx                           ; the index as it was
        mov     [vga_atci],al
        xor     cx,cx
.atc:   mov     dx,[vga_stat]
        in      al,dx
        mov     dx,3C0h
        mov     al,cl
        or      al,20h                          ; keep the screen on
        out     dx,al
        inc     dx
        in      al,dx                           ; 3C1h: data
        stosb
        inc     cx
        cmp     cx,21
        jb      .atc
        mov     dx,[vga_stat]
        in      al,dx
        mov     dx,3C0h
        mov     al,[vga_atci]                   ; the old index back
        out     dx,al
        mov     dx,[vga_stat]
        in      al,dx                           ; flip-flop: index state
        mov     dx,3C7h                         ; DAC: read or write mode?
        in      al,dx
        mov     bl,al
        mov     dx,3C8h
        in      al,dx                           ; its index
        mov     bh,al
        mov     dx,3C7h
        xor     al,al
        out     dx,al
        mov     dx,3C9h
        mov     cx,768
.dac:   in      al,dx
        stosb
        loop    .dac
        and     bl,3
        cmp     bl,3
        je      .rd
        mov     dx,3C8h                         ; it was writing: same index
        mov     al,bh
        out     dx,al
        jmp     short .done
.rd:    mov     dx,3C7h                         ; it was reading
        mov     al,bh
        dec     al
        out     dx,al
.done:  mov     dx,3CEh                         ; SVGA: GC 9-0Bh (bank registers
        in      al,dx                           ; on Cirrus and Paradise)
        mov     ah,al
        mov     cl,9
.ext:   mov     al,cl
        out     dx,al
        inc     dx
        in      al,dx
        dec     dx
        stosb
        inc     cl
        cmp     cl,0Ch
        jb      .ext
        mov     al,ah
        out     dx,al
        popf
        ret
.regs:  in      al,dx                           ; DX index port, CX registers
        mov     ah,al                           ; from 0, index put back
        xor     bx,bx
.r1:    mov     al,bl
        out     dx,al
        inc     dx
        in      al,dx
        dec     dx
        stosb
        inc     bx
        loop    .r1
        mov     al,ah
        out     dx,al
        ret
vga_plane:
        cmp     word [req_len],6+6
        jb      bad_args
        mov     bh,0FFh                         ; bank: none
        cmp     word [req_len],6+7
        jb      .nob
        mov     bh,[si+6]                       ; SVGA bank (GC 9), FFh: none
.nob:   mov     bl,[si+1]                       ; plane
        mov     ax,[si+2]                       ; offset
        mov     cx,[si+4]                       ; length
        cmp     cx,MAXPEEK
        ja      bad_args
        push    ax
        stosw
        mov     ax,cx
        stosw
        pop     si
        cli
        mov     dx,3CEh
        in      al,dx
        push    ax                              ; GC index
        mov     al,5
        out     dx,al
        inc     dx
        in      al,dx
        push    ax                              ; GC 5 (mode)
        and     al,0F7h                         ; read mode 0
        out     dx,al
        dec     dx
        mov     al,4
        out     dx,al
        inc     dx
        in      al,dx
        push    ax                              ; GC 4 (read map)
        cmp     bl,0FFh
        je      .bank
        mov     al,bl
        and     al,3
        out     dx,al
.bank:  dec     dx
        mov     al,9
        out     dx,al
        inc     dx
        in      al,dx
        push    ax                              ; GC 9 (SVGA bank)
        cmp     bh,0FFh
        je      .copy
        mov     al,bh
        out     dx,al
.copy:  push    ds
        mov     ax,0A000h
        mov     ds,ax
        rep     movsb
        pop     ds
        dec     dx                              ; restore GC 9, 4, 5, the index
        mov     al,9
        out     dx,al
        inc     dx
        pop     ax
        cmp     bh,0FFh
        je      .nob9
        out     dx,al
.nob9:  dec     dx
        mov     al,4
        out     dx,al
        inc     dx
        pop     ax
        out     dx,al
        dec     dx
        mov     al,5
        out     dx,al
        inc     dx
        pop     ax
        out     dx,al
        dec     dx
        pop     ax
        out     dx,al
        sti
        jmp     reply

; ----------------------------------------------------------------------------
;  Screenshot key (EDA /SHOT): PrtSc copies the screen into XMS kept for it at
;  once, so a moment can be caught; the host fetches it later (SNAP).
;  XMS layout: 0 'EDSH', 4 kind (0 text/CGA: 32 KB from the segment at 12,
;  1 four planes of 64 KB, 2 windows of 64 KB as the CPU sees A000h, bank by
;  bank on SVGA), 5 planes/windows, 6 number, 8 BIOS ticks, 12 segment,
;  16 BIOS data 40:49-66h, 46 40:84-86h, 64 VGA state (as VGA 0),
;  SHOTHDR: the memory.
; ----------------------------------------------------------------------------
int05:  mov     byte [cs:shot_req],1            ; PrtSc (INT 05h from the BIOS)
        iret

shoot:
        cmp     word [shot_kb],0
        jne     .on
        ret
.on:    pushf
        mov     di,txbuf
        mov     cx,SHOTHDR/2
        xor     ax,ax
        rep     stosw
        mov     di,txbuf+64
        call    vga_state
        sti
        mov     word [txbuf],'ED'
        mov     word [txbuf+2],'SH'
        inc     word [shot_cnt]
        mov     ax,[shot_cnt]
        mov     [txbuf+6],ax
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     si,49h
        mov     di,txbuf+16
        mov     cx,30
        rep     movsb
        mov     si,84h
        mov     di,txbuf+46
        mov     cx,3
        rep     movsb
        mov     ax,[6Ch]
        mov     dx,[6Eh]
        pop     ds
        mov     [txbuf+8],ax
        mov     [txbuf+10],dx
        mov     al,[txbuf+64]                   ; BIOS mode
        mov     bx,0B800h
        cmp     al,4                            ; CGA graphics: B800h
        jb      .t1
        cmp     al,6
        jbe     .k0
.t1:    test    byte [txbuf+64+13],1            ; GC 6: graphics?
        jnz     .gfx
        cmp     al,7
        jne     .k0
        mov     bx,0B000h
.k0:    mov     [txbuf+12],bx                   ; text or CGA: 32 KB
        call    .hdr
        mov     word [xm_len],8000h
        mov     word [xm_len+2],0
        mov     word [xm_so],0
        mov     [xm_so+2],bx
        mov     word [xm_do],SHOTHDR
        mov     word [xm_do+2],0
        call    xms_to
        jmp     .beep
.gfx:   mov     word [txbuf+12],0A000h
        mov     word [xm_len],0                 ; 64 KB each
        mov     word [xm_len+2],1
        mov     word [xm_so],0
        mov     word [xm_so+2],0A000h
        mov     word [xm_do],SHOTHDR
        mov     dx,3CEh                         ; GC index, 4, 5, 9 as they are
        in      al,dx
        mov     [sv_gc],al
        mov     cl,4
        mov     bx,sv_gc+1
.sv:    mov     al,cl
        out     dx,al
        inc     dx
        in      al,dx
        dec     dx
        mov     [bx],al
        inc     bx
        inc     cl
        cmp     cl,6
        jb      .sv
        mov     al,9
        out     dx,al
        inc     dx
        in      al,dx
        dec     dx
        mov     [bx],al
        test    byte [txbuf+64+6],8             ; sequencer 4: chain 4?
        jnz     .k2
        mov     word [txbuf+4],0401h            ; planar: four planes
        call    .hdr
        xor     cx,cx
.pl:    cli
        mov     al,5                            ; read mode 0, read map = plane
        out     dx,al
        inc     dx
        mov     al,[sv_gc+2]
        and     al,0F7h
        out     dx,al
        dec     dx
        mov     al,4
        out     dx,al
        inc     dx
        mov     al,cl
        out     dx,al
        dec     dx
        sti
        mov     [xm_do+2],cx
        call    xms_to
        inc     cx
        cmp     cx,4
        jb      .pl
        cli
        mov     al,4
        out     dx,al
        inc     dx
        mov     al,[sv_gc+1]
        out     dx,al
        dec     dx
        mov     al,5
        out     dx,al
        inc     dx
        mov     al,[sv_gc+2]
        out     dx,al
        dec     dx
        jmp     .gcix
.k2:    mov     cx,1                            ; chain 4: windows of 64 KB
        cmp     byte [txbuf+64],13h             ; SVGA 256 colours: bank by bank
        jbe     .n1
        test    byte [txbuf+64+12],40h
        jz      .n1
        mov     cx,[shot_kb]
        dec     cx
        shr     cx,1
        shr     cx,1
        shr     cx,1
        shr     cx,1
        shr     cx,1
        shr     cx,1
        cmp     cx,16
        jbe     .n0
        mov     cx,16
.n0:    or      cx,cx
        jnz     .n1
        inc     cx
.n1:    mov     byte [txbuf+4],2
        mov     [txbuf+5],cl
        call    .hdr
        mov     bl,16                           ; GC 9 counts 4 KB, or 16 KB
        mov     al,[txbuf+64+832]               ; on Cirrus with GC 0Bh bit 5
        cmp     al,0FFh
        je      .g4
        test    al,20h
        jz      .g4
        mov     bl,4
.g4:    xor     bh,bh                           ; BH = window
.win:   cmp     byte [txbuf+5],1
        je      .one
        cli
        mov     al,9
        out     dx,al
        inc     dx
        mov     al,bh
        mul     bl
        out     dx,al
        dec     dx
.one:   sti
        mov     al,bh
        xor     ah,ah
        mov     [xm_do+2],ax
        push    cx
        call    xms_to
        pop     cx
        inc     bh
        dec     cx
        jnz     .win
        cmp     byte [txbuf+5],1
        je      .gcix
        cli
        mov     al,9
        out     dx,al
        inc     dx
        mov     al,[sv_gc+3]
        out     dx,al
        dec     dx
.gcix:  mov     al,[sv_gc]
        out     dx,al
.beep:  cli
        mov     al,0B6h                         ; a short high beep: done
        out     43h,al
        mov     ax,597                          ; 2 kHz
        out     42h,al
        mov     al,ah
        out     42h,al
        in      al,61h
        or      al,3
        out     61h,al
        mov     byte [shot_beep],3
        popf
        ret
.hdr:   push    word [xm_len]                   ; the first SHOTHDR bytes
        push    word [xm_len+2]
        push    word [xm_so]
        push    word [xm_so+2]
        push    word [xm_do]
        push    word [xm_do+2]
        mov     word [xm_len],SHOTHDR
        mov     word [xm_len+2],0
        mov     word [xm_so],txbuf
        mov     [xm_so+2],cs
        mov     word [xm_do],0
        mov     word [xm_do+2],0
        call    xms_to
        pop     word [xm_do+2]
        pop     word [xm_do]
        pop     word [xm_so+2]
        pop     word [xm_so]
        pop     word [xm_len+2]
        pop     word [xm_len]
        ret

; xms_to: XMS move from conventional memory (xm_so) into ours (xm_do)
xms_to: mov     word [xm_sh],0
        mov     ax,[shot_h]
        mov     [xm_dh],ax
xms_move:
        push    bx
        push    cx
        push    dx
        push    si
        mov     si,xmove
        mov     ah,0Bh
        call    far [xms_ent]
        mov     [xm_err],bl
        pop     si
        pop     dx
        pop     cx
        pop     bx
        ret

; SNAP 0 -> flags (bit 0: on) kb(2) number(2)
; SNAP 1 offset(4) len(2) -> offset(4) len(2) data, from the XMS copy
op_snap:
        cmp     word [req_len],6+1
        jb      .bad
        mov     al,[si]
        or      al,al
        jnz     .rd
        cmp     word [shot_kb],0
        je      .i
        inc     ax
.i:     stosb
        mov     ax,[shot_kb]
        stosw
        mov     ax,[shot_cnt]
        stosw
        jmp     reply
.bad:   jmp     bad_args
.rd:    cmp     al,1
        jne     .bad
        cmp     word [req_len],6+7
        jb      .bad
        cmp     word [shot_kb],0
        jne     .on
        mov     byte [txbuf+48],6               ; status 6: not available
        jmp     reply
.on:    mov     cx,[si+5]
        cmp     cx,MAXPEEK
        ja      .bad
        mov     ax,[si+1]
        stosw
        mov     [xm_so],ax
        mov     ax,[si+3]
        stosw
        mov     [xm_so+2],ax
        mov     ax,cx
        stosw
        inc     ax                              ; XMS moves even lengths
        and     al,0FEh
        mov     [xm_len],ax
        mov     word [xm_len+2],0
        mov     ax,[shot_h]
        mov     [xm_sh],ax
        mov     word [xm_dh],0
        mov     [xm_do],di
        mov     [xm_do+2],cs
        call    xms_move
        or      ax,ax
        jz      .err
        add     di,cx
        jmp     reply
.err:   mov     byte [txbuf+48],5
        mov     di,txbuf+49
        mov     al,[xm_err]
        stosb
        jmp     reply

; KEYS n, n x (ascii | scan<<8): put keystrokes into the BIOS buffer
op_keys:
        cmp     word [req_len],6+1
        jb      bad_args
        mov     cl,[si]
        xor     ch,ch
        cmp     cx,MAXKEYS
        ja      bad_args
        mov     ax,cx
        shl     ax,1
        add     ax,6+1
        cmp     ax,[req_len]
        ja      bad_args
        inc     si
        push    di
        xor     dx,dx                           ; keys stored
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     bx,[80h]                        ; buffer start (AT BIOS)
        mov     bp,[82h]                        ; buffer end
        cmp     bx,1Eh
        jb      .xt
        cmp     bp,bx
        jbe     .xt
        cmp     bp,100h
        ja      .xt
        mov     ax,bp
        sub     ax,bx
        cmp     ax,4
        jb      .xt
        test    al,1
        jz      .loop
.xt:    mov     bx,1Eh                          ; classic XT buffer
        mov     bp,3Eh
.loop:  jcxz    .done
        cli
        mov     di,[1Ch]                        ; tail
        lea     ax,[di+2]
        cmp     ax,bp
        jb      .nowrap
        mov     ax,bx
.nowrap:
        cmp     ax,[1Ah]                        ; head: buffer full?
        je      .full
        push    ax
        mov     ax,[cs:si]
        mov     [di],ax
        pop     ax
        mov     [1Ch],ax
        sti
        add     si,2
        inc     dx
        dec     cx
        jmp     short .loop
.full:  sti
.done:  pop     ds
        pop     di
        mov     al,dl
        stosb
        jmp     reply

;  ---------------------------------------------------------------------------
;  File operations (7 LIST, 8 READ, 9 WRITE, 10 DELETE, 11 MKDIR). They call
;  DOS, so they run only when that is safe; until then the frame is kept and
;  tried again on the next tick or INT 28h. AL = operation, SI = arguments.
;  Errors: status 4 = DOS stayed busy, 5 = DOS error (data: error code),
;  6 = DOS older than 3.10.
;  ---------------------------------------------------------------------------
op_file:
        cmp     byte [has_files],0
        jne     .v
        mov     byte [txbuf+48],6
        jmp     reply
.v:     push    ax
        call    dos_safe
        pop     ax
        jnc     .go
        push    ds                              ; how long has it waited?
        mov     bx,40h                          ; (BIOS tick count, so it does not
        mov     ds,bx                           ; matter how often we try)
        mov     bx,[6Ch]
        pop     ds
        cmp     byte [hold_ticks],0
        jne     .since
        mov     byte [hold_ticks],1
        mov     [hold_start],bx
        jmp     short .wait
.since: sub     bx,[hold_start]
        cmp     bx,HOLDMAX-1                    ; the first try counts as one
        jb      .wait
        mov     byte [hold_ticks],0
        mov     byte [txbuf+48],4               ; DOS stayed busy
        jmp     reply
.wait:  mov     byte [keep_rx],1                ; no reply yet
        ret
.go:    mov     byte [hold_ticks],0
        push    ax
        call    dos_enter
        pop     ax
        cmp     al,8                            ; anything but reading or
        je      .l                              ; writing: close a kept file
        cmp     al,9                            ; first, so DOS has its size
        je      .l
        call    fh_close
.l:     cmp     al,7
        jne     .r
        call    f_list
        jmp     short .done
.r:     cmp     al,8
        jne     .w
        call    f_read
        jmp     short .done
.w:     cmp     al,9
        jne     .d
        call    f_write
        jmp     short .done
.d:     cmp     al,10
        jne     .m
        call    f_delete
        jmp     short .done
.m:     cmp     al,11
        jne     .b
        call    f_mkdir
        jmp     short .done
.b:     call    f_reboot
.done:  call    dos_leave
        jmp     reply

; dos_safe: CF=0 if DOS may be called now. From INT 28h InDOS may be 1
; (DOS waits for a key); from the timer it must be 0 and no INT 13h running.
dos_safe:
        les     bx,[indos_ptr]
        mov     al,[es:bx]
        push    cs
        pop     es
        cmp     byte [in28],0
        je      .timer
        cmp     al,1
        ja      .no
        jmp     short .err
.timer: or      al,al
        jnz     .no
        cmp     byte [in13],0
        jne     .no
.err:   push    ds
        lds     bx,[indos_ptr]
        mov     al,[bx-1]                       ; ErrorMode (critical error)
        pop     ds
        or      al,al
        jnz     .no
        clc
        ret
.no:    stc
        ret

; dos_enter / dos_leave: our own PSP, DTA, Ctrl-C and critical error handlers
; while we use DOS; everything of the interrupted program is put back after.
dos_enter:
        mov     ah,51h
        int     21h
        mov     [save_psp],bx
        mov     bx,cs
        mov     ah,50h
        int     21h
        mov     ah,2Fh
        int     21h
        mov     [save_dta],bx
        mov     [save_dta+2],es
        push    cs
        pop     es
        mov     dx,dta
        mov     ah,1Ah
        int     21h
        push    es
        xor     ax,ax
        mov     es,ax
        cli
        mov     ax,[es:23h*4]
        mov     [old23],ax
        mov     ax,[es:23h*4+2]
        mov     [old23+2],ax
        mov     ax,[es:24h*4]
        mov     [old24],ax
        mov     ax,[es:24h*4+2]
        mov     [old24+2],ax
        mov     word [es:23h*4],int23
        mov     [es:23h*4+2],cs
        mov     word [es:24h*4],int24
        mov     [es:24h*4+2],cs
        sti
        pop     es
        ret

dos_leave:
        push    es
        xor     ax,ax
        mov     es,ax
        cli
        mov     ax,[old23]
        mov     [es:23h*4],ax
        mov     ax,[old23+2]
        mov     [es:23h*4+2],ax
        mov     ax,[old24]
        mov     [es:24h*4],ax
        mov     ax,[old24+2]
        mov     [es:24h*4+2],ax
        sti
        pop     es
        push    ds
        lds     dx,[save_dta]
        mov     ah,1Ah
        int     21h
        pop     ds
        mov     bx,[save_psp]
        mov     ah,50h
        int     21h
        ret

int23:  iret                                    ; no Ctrl-C while we work
int24:  mov     al,3                            ; critical error: fail the call
        iret

; path_at: SI = 0-terminated path inside the request. CF=1 if it is not
; terminated before the end of the request or is too long. DX = path.
path_at:
        mov     dx,si
        mov     cx,[req_ptr]
        add     cx,[req_len]                    ; end of the request
        sub     cx,si
        jbe     .bad
        cmp     cx,MAXPATH
        jbe     .s
        mov     cx,MAXPATH
.s:     push    di
        push    es
        push    cs
        pop     es
        mov     di,si
        xor     al,al
        repne   scasb
        pop     es
        pop     di
        jne     .bad
        clc
        ret
.bad:   stc
        ret

dos_error:                                      ; AL = DOS error code
        mov     byte [txbuf+48],5
        mov     di,txbuf+49
        stosb
        ret

file_bad:
        mov     byte [txbuf+48],2
        mov     di,txbuf+49
        ret

; LIST skip(2) attr(1) pattern -> n(1) more(1) n x [attr time date size(4) name(13)]
f_list:
        mov     ax,[req_len]
        cmp     ax,6+4
        jb      file_bad
        mov     ax,[si]
        mov     [fl_skip],ax
        mov     cl,[si+2]
        xor     ch,ch
        add     si,3
        push    cx
        call    path_at
        pop     cx
        jc      file_bad
        mov     ah,4Eh                          ; find first
        int     21h
        mov     bx,di                           ; BX = n, more (MOV and
        mov     word [di],0                     ; LEA keep the carry flag)
        lea     di,[di+2]
        jnc     .skip
        cmp     ax,18                           ; no (more) files
        je      .ok
        cmp     ax,2
        je      .ok
        jmp     dos_error
.skip:  mov     cx,[fl_skip]
.sk:    jcxz    .take
        push    cx
        mov     ah,4Fh
        int     21h
        pop     cx
        jc      .ok
        dec     cx
        jmp     short .sk
.take:  xor     cx,cx
.e:     mov     si,dta+21                       ; attr, time, date, size, name
        movsb
        movsw
        movsw
        movsw
        movsw
        push    cx
        mov     cx,13
        rep     movsb
        pop     cx
        inc     cx
        cmp     cx,MAXLIST
        jae     .full
        push    cx
        mov     ah,4Fh
        int     21h
        pop     cx
        jnc     .e
        jmp     short .fin
.full:  mov     byte [bx+1],1                   ; maybe more: ask again with skip
.fin:   mov     [bx],cl
.ok:    ret

; READ offset(4) len(2) path -> offset(4) size(4) count(2) data
f_read:
        cmp     word [req_len],6+7
        jb      file_bad
        mov     cx,[si+4]
        cmp     cx,MAXPEEK
        ja      file_bad
        push    si
        add     si,6
        call    path_at
        pop     si
        jc      file_bad
        mov     al,8
        call    fh_get                          ; still open from the last read?
        jnc     .op
        mov     ax,3D00h                        ; open for reading
        int     21h
        jnc     .new
        jmp     dos_error
.new:   mov     bx,ax
        mov     al,8
        call    fh_keep
.op:    mov     ax,4202h                        ; size: seek to the end
        xor     cx,cx
        xor     dx,dx
        int     21h
        jc      .err
        mov     [di+4],ax
        mov     [di+6],dx
        mov     ax,[si]                         ; offset
        mov     [di],ax
        mov     dx,ax
        mov     ax,[si+2]
        mov     [di+2],ax
        mov     cx,ax
        mov     ax,4200h
        int     21h
        jc      .err
        mov     cx,[si+4]
        lea     dx,[di+10]
        mov     ah,3Fh
        int     21h
        jc      .err
        mov     [di+8],ax
        add     di,10
        add     di,ax
        ret
.err:   call    fh_drop
        jmp     dos_error

; WRITE offset(4) flags(1) len(2) data path -> written(2)
; flags bit 0: create the file new (offset must be 0)
f_write:
        cmp     word [req_len],6+8
        jb      .bad
        mov     cx,[si+5]                       ; data length
        cmp     cx,MAXPEEK
        ja      .bad
        push    si
        add     si,7
        add     si,cx                           ; path after the data
        call    path_at
        pop     si
        jc      .bad
        test    byte [si+4],1
        jz      .open
        call    fh_close
        mov     ah,3Ch                          ; create (or truncate)
        xor     cx,cx
        int     21h
        jmp     short .opened
.bad:   jmp     file_bad
.open:  mov     al,9
        call    fh_get                          ; still open from the last write?
        jnc     .op
        mov     ax,3D01h                        ; open for writing
        int     21h
.opened:
        jnc     .new
        jmp     dos_error
.new:   mov     bx,ax
        mov     al,9
        call    fh_keep
.op:    mov     dx,[si]
        mov     cx,[si+2]
        mov     ax,4200h
        int     21h
        jc      .err
        mov     cx,[si+5]
        lea     dx,[si+7]
        mov     ah,40h
        int     21h
        jc      .err
        stosw                                   ; bytes written
        ret
.err:   call    fh_drop
        jmp     dos_error

; The file of a read or write stays open for the next request on it, and
; is closed a second after the last one, or before any other file request.
; Opening and closing for every piece wrote the directory each time: slow
; on a floppy or an old disk, and the program on the screen had to wait.

; fh_close: close the kept file (DOS may be called, our PSP is set)
fh_close:
        cmp     word [fh],0FFFFh
        je      .r
        push    ax
        push    bx
        mov     bx,0FFFFh
        xchg    bx,[fh]
        mov     byte [fh_due],0
        mov     ah,3Eh
        int     21h
        pop     bx
        pop     ax
.r:     ret

; fh_get: AL = 8 read / 9 write, DX = path. CF=0 and BX = the kept handle
; if it is this file for the same use; otherwise the kept file is closed.
fh_get:
        cmp     word [fh],0FFFFh
        je      .no
        cmp     al,[fh_mode]
        jne     .cl
        push    si
        push    di
        mov     si,dx
        mov     di,fh_path
.c:     mov     ah,[si]
        cmp     ah,[di]
        jne     .ne
        inc     si
        inc     di
        or      ah,ah
        jnz     .c
        pop     di
        pop     si
        mov     bx,[fh]
        mov     byte [fh_idle],FHIDLE
        mov     byte [fh_due],0
        clc
        ret
.ne:    pop     di
        pop     si
.cl:    call    fh_close
.no:    stc
        ret

; fh_keep: BX = handle just opened, DX = path, AL = 8 / 9
fh_keep:
        push    si
        push    di
        push    cx
        mov     [fh_mode],al
        mov     si,dx
        mov     di,fh_path
        mov     cx,MAXPATH
.l:     lodsb
        mov     [di],al
        inc     di
        or      al,al
        loopnz  .l
        mov     byte [fh_idle],FHIDLE
        mov     byte [fh_due],0
        mov     [fh],bx
        pop     cx
        pop     di
        pop     si
        ret

; fh_drop: BX = a handle after an error: close it, forget it if kept
fh_drop:
        push    ax
        cmp     bx,[fh]
        jne     .c
        mov     word [fh],0FFFFh
        mov     byte [fh_due],0
.c:     mov     ah,3Eh
        int     21h
        pop     ax
        ret

; REBOOT: flush the disk buffers (DOS and SMARTDRV), answer, and restart on
; the second timer tick from now, so the reply is on its way first.
f_reboot:
        mov     ah,0Dh                          ; DOS: write all buffers
        int     21h
        mov     ax,4A10h                        ; SMARTDRV: commit the cache
        mov     bx,1
        int     2Fh
        mov     byte [reboot_due],2
        ret

do_reboot:                                      ; from the timer, never returns
        cli
        mov     ax,40h
        mov     ds,ax
        mov     word [72h],1234h                ; warm boot: no memory test
        cmp     byte [cs:has_kbc],0
        je      .bios
        mov     cx,4000
.w:     in      al,64h                          ; AT: pulse the reset line
        test    al,2
        loopnz  .w
        mov     al,0FEh
        out     64h,al
        mov     cx,8000
.h:     loop    .h
.bios:  jmp     0FFFFh:0000h                    ; PC/XT, or if that did not work

; DELETE path, MKDIR path
f_delete:
        mov     ah,41h
        jmp     short f_pathcall
f_mkdir:
        mov     ah,39h
f_pathcall:
        push    ax
        call    path_at
        pop     ax
        jc      .bad
        int     21h
        jnc     .ok
        jmp     dos_error
.ok:    ret
.bad:   jmp     file_bad

; MSGGET last_id(1) -> id(1) len(1) text: the newest message from the DOS user
; if its number differs from last_id, else len 0 (asking again is harmless).
op_msgget:
        call    heard                           ; the AI is listening
        mov     al,[in_id]
        stosb
        cmp     word [req_len],6+1
        jb      .none
        cmp     al,[si]
        je      .none
        mov     ax,[si-2]                       ; sequence number of this request
        cmp     byte [in_taken],0               ; a message goes out only once
        je      .take                           ; (a new host must not get an old
        cmp     ax,[taken_seq]                  ; one again), except to a retry
        jne     .none                           ; of the same request
.take:  mov     byte [in_taken],1
        mov     [taken_seq],ax
        mov     cl,[in_len]
        xor     ch,ch
        mov     al,cl
        stosb
        mov     si,in_text
        rep     movsb
        jmp     reply
.none:  xor     al,al
        stosb
        jmp     reply

; MSGPUT text: the AI's answer, CHAT.COM shows it.
op_msgput:
        mov     cx,[req_len]
        sub     cx,6
        cmp     cx,OUTMAX
        jbe     .ok
        mov     cx,OUTMAX
.ok:    push    di
        mov     di,out_text
        rep     movsb
        pop     di
        mov     ax,[req_len]
        sub     ax,6
        cmp     ax,OUTMAX
        jbe     .set
        mov     ax,OUTMAX
.set:   mov     [out_len],ax
        jmp     reply

; SCAN n, n bytes: scan codes (set 1, with E0 prefixes) to type through the
; keyboard controller, so that programs with their own INT 9 handler get them
; too. They are queued here and fed on the following timer ticks.
op_scan:
        cmp     byte [has_kbc],0
        jne     .ok
        mov     byte [txbuf+48],3               ; status 3: no keyboard controller
        jmp     reply
.ok:    cmp     word [req_len],6+1
        jb      .bad
        mov     cl,[si]
        xor     ch,ch
        mov     ax,cx
        add     ax,6+1
        cmp     ax,[req_len]
        ja      .bad
        inc     si
        xor     dx,dx                           ; bytes queued
        mov     bl,[sq_tail]
.q:     jcxz    .done
        mov     al,bl
        inc     al
        and     al,SQSIZE-1
        cmp     al,[sq_head]                    ; full?
        je      .done
        xor     bh,bh
        mov     ah,[si]
        mov     [bx+sq],ah
        mov     bl,al
        inc     si
        inc     dx
        dec     cx
        jmp     short .q
.done:  mov     [sq_tail],bl
        mov     al,dl
        stosb
        mov     al,[sq_head]                    ; free space left
        sub     al,bl
        dec     al
        and     al,SQSIZE-1
        stosb
        jmp     reply
.bad:   jmp     bad_args

; MOUSE sub ...
;  sub 0: state. Reply: flags (bit 0 = IRQ 12 open, bit 1 = mouse driver
;         INT 33h present), x, y, buttons (le16 each, from INT 33h function
;         3; 0 without a driver), free bytes in the mouse queue.
;  sub 1, n, n bytes: PS/2 mouse bytes (3-byte packets) to feed through the
;         keyboard controller. Reply: bytes queued, free bytes.
op_mouse:
        cmp     byte [has_kbc],0
        jne     .ok
        mov     byte [txbuf+48],3               ; status 3: no keyboard controller
        jmp     reply
.ok:    cmp     word [req_len],6+1
        jb      .bad
        mov     al,[si]
        or      al,al
        jz      .state
        cmp     al,1
        jne     .bad
        cmp     word [req_len],6+2
        jb      .bad
        mov     cl,[si+1]
        xor     ch,ch
        mov     ax,cx
        add     ax,6+2
        cmp     ax,[req_len]
        ja      .bad
        add     si,2
        xor     dx,dx
        mov     bl,[mq_tail]
.q:     jcxz    .done
        mov     al,bl
        inc     al
        and     al,MQSIZE-1
        cmp     al,[mq_head]
        je      .done
        xor     bh,bh
        mov     ah,[si]
        mov     [bx+mq],ah
        mov     bl,al
        inc     si
        inc     dx
        dec     cx
        jmp     short .q
.done:  mov     [mq_tail],bl
        mov     al,dl
        stosb
        jmp     short .free
.bad:   jmp     bad_args
.state: xor     dx,dx                           ; DL = flags
        in      al,0A1h
        test    al,10h
        jnz     .m
        or      dl,1
.m:     xor     bx,bx
        xor     cx,cx
        xor     si,si
        push    es
        mov     es,bx
        mov     ax,[es:33h*4+2]                 ; a mouse driver: INT 33h set,
        or      ax,ax                           ; and not just an IRET
        jz      .nod
        mov     bx,[es:33h*4]
        mov     es,ax
        cmp     byte [es:bx],0CFh
        mov     bx,0
        je      .nod
        pop     es
        or      dl,2
        push    dx
        push    di
        mov     ax,3                            ; position and buttons
        int     33h
        mov     si,dx
        pop     di
        pop     dx
        push    es
.nod:   pop     es
        mov     al,dl
        stosb
        mov     ax,cx
        stosw
        mov     ax,si
        stosw
        mov     ax,bx
        stosw
.free:  mov     al,[mq_head]
        sub     al,[mq_tail]
        dec     al
        and     al,MQSIZE-1
        stosb
        jmp     reply

; feed_keys: give queued scan codes to the keyboard controller (command D2h:
; "write keyboard output buffer"). Each one raises IRQ 1 like a real key; the
; next one waits until INT 9 has read it.
feed_keys:
        cmp     byte [has_kbc],0
        je      .r
        mov     bl,[sq_head]                    ; nothing queued: stay as we are
        cmp     bl,[sq_tail]
        je      .r
        sti                                     ; INT 9 must take each code
        mov     cx,FEEDMAX
.next:  mov     bl,[sq_head]
        cmp     bl,[sq_tail]
        je      .r
        call    kbc_idle                        ; nothing in or out
        jc      .r
        cli
        mov     al,0D2h
        out     64h,al
        call    kbc_inwait
        xor     bh,bh
        mov     al,[bx+sq]
        out     60h,al
        sti
        inc     bl
        and     bl,SQSIZE-1
        mov     [sq_head],bl
        call    kbc_outwait                     ; let INT 9 take it
        jc      .r
        loop    .next
.r:     jmp     feed_mouse

; feed_mouse: give queued PS/2 mouse bytes to the keyboard controller (command
; D3h: "write auxiliary output buffer"). Each one raises IRQ 12 as if the
; mouse had sent it, so mouse drivers and games with their own handler get
; it alike. Only while IRQ 12 is open at the PIC: if nobody reads the bytes,
; they would block the keyboard.
feed_mouse:
        cmp     byte [has_kbc],0
        je      .r
        mov     bl,[mq_head]
        cmp     bl,[mq_tail]
        je      .r
        in      al,0A1h
        test    al,10h
        jnz     .r
        sti
        mov     cx,MFEEDMAX
.next:  mov     bl,[mq_head]
        cmp     bl,[mq_tail]
        je      .r
        call    kbc_idle
        jc      .r
        cli
        mov     al,0D3h
        out     64h,al
        call    kbc_inwait
        xor     bh,bh
        mov     al,[bx+mq]
        out     60h,al
        sti
        inc     bl
        and     bl,MQSIZE-1
        mov     [mq_head],bl
        call    kbc_outwait                     ; let the IRQ 12 handler take it
        jc      .r
        loop    .next
.r:     ret

kbc_idle:                                       ; CF=1 if the controller stays busy
        push    cx
        mov     cx,4000
.w:     in      al,64h
        test    al,3                            ; output full or input full
        jz      .ok
        loop    .w
        pop     cx
        stc
        ret
.ok:    pop     cx
        clc
        ret

kbc_inwait:                                     ; wait for the input buffer to empty
        push    cx
        mov     cx,4000
.w:     in      al,64h
        test    al,2
        loopnz  .w
        pop     cx
        ret

kbc_outwait:                                    ; wait until the byte is there, then
        push    cx                              ; until INT 9 has read port 60h (the
        mov     cx,8000                         ; controller, or an emulator, may take
.s:     in      al,64h                          ; a while to show it)
        test    al,1
        jnz     .there
        loop    .s
        pop     cx                              ; never showed up: count it as read
        clc
        ret
.there: mov     cx,8000
.w:     in      al,64h
        test    al,1
        jz      .ok
        loop    .w
        pop     cx
        stc
        ret
.ok:    pop     cx
        clc
        ret

; ----------------------------------------------------------------------------
;  beacon: call-home mode. Ask for the host's MAC with ARP until it is known,
;  then send a BEACON (operation 85h, HELLO data) to host:port. The host
;  answers through the same path, which also works behind NAT (86Box SLiRP).
; ----------------------------------------------------------------------------
beacon:
        cmp     byte [have_hmac],0
        jne     .send
        mov     di,txbuf                        ; ARP request
        mov     ax,0FFFFh
        stosw
        stosw
        stosw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     ax,0608h
        stosw
        mov     ax,0100h
        stosw
        mov     ax,0008h
        stosw
        mov     ax,0406h
        stosw
        mov     ax,0100h                        ; oper 1 = request
        stosw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     si,myip
        movsw
        movsw
        xor     ax,ax                           ; target hw address unknown
        stosw
        stosw
        stosw
        mov     si,host_ip
        movsw
        movsw
        xor     ax,ax
        mov     cx,9
        rep     stosw
        mov     cx,60
        jmp     pkt_send
.send:
        mov     si,host_mac
        mov     di,r_mac
        movsw
        movsw
        movsw
        mov     si,host_ip
        movsw                                   ; r_ip follows r_mac
        movsw
        mov     ax,[myport]                     ; r_port
        stosw
        mov     di,txbuf+42
        mov     ax,'ED'
        stosw
        mov     ax,(85h << 8) | PROTO
        stosw
        xor     ax,ax                           ; sequence 0, status OK
        stosw
        stosb
        call    hello_data
        mov     cx,di
        sub     cx,txbuf+42
        jmp     send_udp

; ----------------------------------------------------------------------------
;  send_udp: CX = payload length (payload already at txbuf+42)
; ----------------------------------------------------------------------------
send_udp:
        push    cx
        mov     di,txbuf
        mov     si,r_mac
        movsw
        movsw
        movsw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     ax,0008h
        stosw
        mov     ax,0045h                        ; version 4, IHL 5, TOS 0
        stosw
        mov     ax,cx
        add     ax,28
        xchg    ah,al
        stosw
        mov     ax,[ipid]
        inc     word [ipid]
        xchg    ah,al
        stosw
        xor     ax,ax                           ; no fragmentation
        stosw
        mov     ax,1140h                        ; TTL 64, protocol 17
        stosw
        xor     ax,ax                           ; checksum, filled below
        stosw
        mov     si,myip
        movsw
        movsw
        mov     si,r_ip
        movsw
        movsw
        push    di
        mov     si,txbuf+14
        mov     cx,10
        xor     dx,dx
.cs:    lodsw
        add     dx,ax
        adc     dx,0
        loop    .cs
        not     dx
        mov     [txbuf+24],dx
        pop     di
        mov     ax,[myport]
        stosw
        mov     ax,[r_port]
        stosw
        pop     cx
        mov     ax,cx
        add     ax,8
        xchg    ah,al
        stosw
        xor     ax,ax                           ; no UDP checksum
        stosw
        add     cx,42
        cmp     cx,60
        jae     .send
        mov     di,cx
        add     di,txbuf
        mov     ax,60
        sub     ax,cx
        mov     cx,ax
        xor     al,al
        rep     stosb
        mov     cx,60
.send:  inc     word [txcount]
; fall through
pkt_send:                                       ; CX = frame length
        pushf                                   ; while the driver sends, no
        cli                                     ; hardware interrupt may come,
        in      al,21h                          ; even if it enables them: under
        mov     [imr_save],al                   ; a DOS extender a nested one
        in      al,0A1h                         ; crashed Pirates! Gold (X32)
        mov     [imr_save+1],al
        mov     al,0FFh
        out     0A1h,al
        out     21h,al
        cmp     byte [cpu386],0                 ; 386 and up: the driver may use
        je      .send                           ; 32-bit registers and FS/GS and
        db      66h,60h                         ; not keep them, but the code we
        db      0Fh,0A0h                        ; interrupted may need them (a DOS
        db      0Fh,0A8h                        ; extender in real mode):
.send:  mov     si,txbuf                        ; PUSHAD, PUSH FS, PUSH GS
        mov     ah,4
        call    pkt_call
        cli
        cmp     byte [cpu386],0
        je      .sent
        db      0Fh,0A9h                        ; POP GS, POP FS, POPAD
        db      0Fh,0A1h
        db      66h,61h
.sent:  mov     al,[imr_save+1]                 ; the masks as they were
        out     0A1h,al
        mov     al,[imr_save]
        out     21h,al
        popf
        ret

; ----------------------------------------------------------------------------
;  Buffers and stack (resident)
; ----------------------------------------------------------------------------
        align   2
rxbuf     times RXMAX+2 db 0
txbuf     times RXMAX+2 db 0
stack     times STACKSZ db 0
stack_top:
resident_end:

RESPARAS  equ   (resident_end - $$ + 100h + 15) / 16
LAYOUT    equ   (resident_end - $$) ^ (pkt_real - $$) ^ (cl_ip - $$)   ; changes with the resident layout

; ============================================================================
;  Transient part: everything below is dropped when the TSR stays resident
; ============================================================================

init:
        cld
        mov     dx,msg_banner
        call    print
        call    parse_cmdline
        jc      usage
        cmp     byte [opt_help],0
        jne     usage

        mov     ax,MUXID*256                    ; already installed?
        xor     bx,bx
        xor     cx,cx
        int     2Fh
        cmp     al,0FFh
        jne     .notinst
        cmp     bx,'DA'
        jne     .notinst
        cmp     byte [opt_u],0
        jne     .remove
        mov     dx,msg_already
        jmp     fail
.remove:
        push    cx
        mov     ax,MUXID*256+0FEh               ; ask it to take itself out
        int     2Fh                             ; (any version that knows it)
        pop     cx
        cmp     al,0FEh                         ; not known: an early build
        je      .early
        or      al,al
        jz      .freed
        mov     dx,msg_cant
        cmp     al,1
        je      .f
        mov     dx,msg_busy
        cmp     al,2
        je      .f
        mov     dx,msg_wait
.f:     jmp     fail
.freed: mov     ah,49h                          ; ES = its memory
        int     21h
        mov     dx,msg_removed
        call    print
        mov     ax,4C00h
        int     21h
.early: cmp     cx,LAYOUT                       ; the same build: remove it
        je      uninstall                       ; the old way
        mov     dx,msg_otherver
        jmp     fail
.notinst:
        cmp     byte [opt_u],0
        je      .install
        mov     dx,msg_notinst
        jmp     fail

.install:
        call    read_mtcp_cfg
        cmp     byte [ip_set],0
        jne     .haveip
        mov     dx,msg_noip
        jmp     fail
.haveip:
        cmp     byte [host_mode],0
        jne     .chkhost
        cmp     word [myip],000Ah               ; 10.0.2.x = 86Box SLiRP:
        jne     .hostok                         ; the PC is 10.0.2.2
        cmp     byte [myip+2],2
        jne     .hostok
        mov     word [host_ip],000Ah
        mov     word [host_ip+2],0202h
        mov     byte [host_mode],1
        jmp     short .hostok
.chkhost:
        mov     ax,[host_ip]                    ; /HOST: must not be our own address
        cmp     ax,[myip]
        jne     .hostok
        mov     ax,[host_ip+2]
        cmp     ax,[myip+2]
        jne     .hostok
        mov     dx,msg_hostself
        jmp     fail
.hostok:
        call    find_pktdrv
        jnc     .havedrv
        mov     dx,msg_nodrv
        jmp     fail
.havedrv:
        mov     ah,30h
        int     21h
        mov     [dosver],ax
        cmp     al,3                            ; files need DOS 3.10+
        ja      .files
        jb      .nofiles
        cmp     ah,10
        jb      .nofiles
.files: mov     byte [has_files],1
.nofiles:
        mov     ax,6601h                        ; active code page (DOS 3.3+)
        int     21h
        jc      .nocp
        mov     [codepage],bx
.nocp:  mov     ax,0AD80h                       ; KEYB loaded?
        int     2Fh
        cmp     al,0FFh
        jne     .nokeyb
        mov     byte [keyb],1
.nokeyb:
        mov     ah,34h                          ; InDOS flag
        int     21h
        mov     [indos_ptr],bx
        mov     [indos_ptr+2],es
        push    cs
        pop     es

        cmp     byte [kbd_bios],0               ; keyboard controller?
        jne     .nokbc
        push    es
        mov     ax,0F000h
        mov     es,ax
        mov     al,[es:0FFFEh]                  ; BIOS model byte
        pop     es
        cmp     al,0FFh                         ; PC
        je      .nokbc
        cmp     al,0FEh                         ; XT
        je      .nokbc
        cmp     al,0FBh                         ; XT
        je      .nokbc
        cmp     al,0FDh                         ; PCjr
        je      .nokbc
        mov     byte [has_kbc],1
.nokbc:

        mov     ax,01FFh                        ; driver_info
        xor     bx,bx
        call    pkt_call
        jc      .drvbad
        cmp     ch,1                            ; DIX Ethernet
        je      .drvok
.drvbad:
        mov     dx,msg_notether
        jmp     fail
.drvok:
        mov     si,type_ip
        call    access_type
        jnc     .h1
        mov     dx,msg_access
        jmp     fail
.h1:    mov     [h_ip],ax
        mov     si,type_arp
        call    access_type
        jnc     .h2
        mov     bx,[h_ip]
        mov     ah,3
        call    pkt_call
        mov     dx,msg_access
        jmp     fail
.h2:    mov     [h_arp],ax

        mov     ah,6                            ; get_address
        mov     bx,[h_ip]
        push    cs
        pop     es
        mov     di,mymac
        mov     cx,6
        call    pkt_call

        pushf                                   ; 386 or newer? (FLAGS bits 12-15:
        pop     ax                              ; always 1 on an 8086, always 0
        mov     cx,ax                           ; on a 286 in real mode)
        and     ax,0FFFh
        push    ax
        popf
        pushf
        pop     ax
        and     ax,0F000h
        cmp     ax,0F000h
        je      .not386
        mov     ax,cx
        or      ax,0F000h
        push    ax
        popf
        pushf
        pop     ax
        test    ax,0F000h
        jz      .not386
        mov     byte [cpu386],1
.not386:
        push    cx
        popf
        mov     ax,3509h                        ; the keyboard handler now (BIOS,
        int     21h                             ; KEYB): the chat window uses it
        mov     [inst09],bx
        mov     [inst09+2],es
        mov     ax,3508h                        ; hook INT 08h and 2Fh
        int     21h
        mov     [old08],bx
        mov     [old08+2],es
        mov     ax,352Fh
        int     21h
        mov     [old2f],bx
        mov     [old2f+2],es
        mov     dx,int08
        mov     ax,2508h
        int     21h
        mov     dx,int2f
        mov     ax,252Fh
        int     21h
        mov     ax,3513h
        int     21h
        mov     [old13],bx
        mov     [old13+2],es
        mov     ax,3528h
        int     21h
        mov     [old28],bx
        mov     [old28+2],es
        push    cs
        pop     es
        mov     dx,int13
        mov     ax,2513h
        int     21h
        mov     dx,int28
        mov     ax,2528h
        int     21h
        mov     dx,pktint                       ; share the packet driver
        mov     al,[pktvec]
        mov     ah,25h
        int     21h
        mov     ax,3567h                        ; EMS/VCPI there (EMM386)?
        int     21h
        mov     ax,es
        or      ax,ax
        jz      .no67
        mov     [old67],bx
        mov     [old67+2],es
        push    cs
        pop     es
        mov     dx,int67
        mov     ax,2567h
        int     21h
.no67:
        cmp     word [shot_want],0              ; /SHOT: XMS for the screenshot key
        je      .noshot
        mov     byte [shot_msg],2
        mov     ax,4300h
        int     2Fh
        cmp     al,80h
        jne     .noshot
        mov     ax,4310h
        int     2Fh
        mov     [xms_ent],bx
        mov     [xms_ent+2],es
        push    cs
        pop     es
        mov     byte [shot_msg],3
        mov     dx,[shot_want]
        mov     ah,9
        call    far [xms_ent]
        or      ax,ax
        jz      .noshot
        mov     [shot_h],dx
        mov     ax,[shot_want]
        mov     [shot_kb],ax
        mov     byte [shot_msg],1
        mov     ax,3505h
        int     21h
        mov     [old05],bx
        mov     [old05+2],es
        push    cs
        pop     es
        mov     dx,int05
        mov     ax,2505h
        int     21h
.noshot:

        mov     es,[2Ch]                        ; free the environment
        mov     ah,49h
        int     21h
        mov     word [2Ch],0

        call    print_status
        mov     dx,msg_shot1
        cmp     byte [shot_msg],1
        je      .sm1
        mov     dx,msg_shot2
        cmp     byte [shot_msg],2
        je      .sm
        mov     dx,msg_shot3
        cmp     byte [shot_msg],3
        jne     .smx
.sm:    call    print
        jmp     short .smx
.sm1:   call    print
        mov     ax,[shot_kb]
        call    print_dec16
        mov     dx,msg_shot1b
        call    print
.smx:   mov     byte [ready],1
        mov     dx,RESPARAS
        mov     ax,3100h
        int     21h

; --- AGENT /U ---------------------------------------------------------------
uninstall:                                      ; ES = resident segment
        mov     [res_seg],es
        mov     ax,3508h
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     ax,352Fh
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     ax,3513h
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     ax,3528h
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     es,[res_seg]
        mov     al,[es:pktvec]
        mov     ah,35h
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     es,[res_seg]
        cmp     word [es:cl_ip+2],0             ; a network program still
        jne     .busy                           ; uses the shared driver
        cmp     word [es:cl_arp+2],0
        jne     .busy
        cmp     word [es:cl_all+2],0
        jne     .busy
        mov     byte [es:ready],0
        mov     ax,[es:pkt_real]
        mov     [pkt_real],ax
        mov     ax,[es:pkt_real+2]
        mov     [pkt_real+2],ax
        push    ds                              ; restore vectors
        lds     dx,[es:pkt_real]
        mov     al,[es:pktvec]
        mov     ah,25h
        int     21h
        pop     ds
        push    ds
        lds     dx,[es:old08]
        mov     ax,2508h
        int     21h
        pop     ds
        push    ds
        lds     dx,[es:old2f]
        mov     ax,252Fh
        int     21h
        pop     ds
        push    ds
        lds     dx,[es:old13]
        mov     ax,2513h
        int     21h
        pop     ds
        push    ds
        lds     dx,[es:old28]
        mov     ax,2528h
        int     21h
        pop     ds
        mov     bx,[es:h_ip]                    ; release_type
        mov     ah,3
        call    pkt_call
        mov     es,[res_seg]
        mov     bx,[es:h_arp]
        mov     ah,3
        call    pkt_call
        mov     es,[res_seg]
        mov     ah,49h
        int     21h
        mov     dx,msg_removed
        call    print
        mov     ax,4C00h
        int     21h
.cant:
        mov     dx,msg_cant
        jmp     fail
.busy:  mov     dx,msg_busy
        jmp     fail

usage:
        mov     dx,msg_usage
        call    print
        mov     ax,4C01h
        int     21h

fail:                                           ; DX = message
        call    print
        mov     ax,4C01h
        int     21h

; --- packet driver helpers --------------------------------------------------
access_type:                                    ; SI = 2-byte type
        mov     ax,0201h                        ; access_type, class 1
        mov     bx,0FFFFh                       ; any type of card
        xor     dl,dl
        mov     cx,2
        push    cs
        pop     es
        mov     di,receiver
        call    pkt_call
        ret

find_pktdrv:                                    ; CF=1 if none
        cmp     byte [int_set],0
        je      .scan
        mov     al,[pktvec]
        call    check_vec
        ret
.scan:  mov     al,60h
.next:  push    ax
        call    check_vec
        pop     ax
        jnc     .found
        inc     al
        cmp     al,80h
        jbe     .next
        stc
        ret
.found: mov     [pktvec],al
        clc
        ret

check_vec:                                      ; AL = vector, CF=1 if no driver
        mov     ah,35h
        int     21h
        mov     [pkt_real],bx
        mov     [pkt_real+2],es
        lea     di,[bx+3]
        mov     si,pkt_sig
        mov     cx,8
        repe    cmpsb
        je      .yes
        stc
        ret
.yes:   clc
        ret

; --- command line -----------------------------------------------------------
parse_cmdline:                                  ; CF=1 on a bad option
        mov     si,81h
        mov     cl,[80h]
        xor     ch,ch
        mov     bx,cx
        mov     byte [bx+81h],0
        call    upcase_z
.loop:  call    skip_sp
        lodsb
        or      al,al
        jz      .ok
        cmp     al,'/'
        je      .opt
        cmp     al,'-'
        je      .opt
        stc
        ret
.opt:   mov     di,k_ip
        call    match
        jnc     .ip
        mov     di,k_name
        call    match
        jnc     .name
        mov     di,k_port
        call    match
        jnc     .port
        mov     di,k_int
        call    match
        jnc     .int
        mov     di,k_host
        call    match
        jnc     .host
        mov     di,k_kbdbios
        call    match
        jnc     .kbdbios
        mov     di,k_nosti
        call    match
        jnc     .nosti
        mov     di,k_shot
        call    match
        jnc     .shot
        lodsb
        cmp     al,'U'
        je      .u
        cmp     al,'?'
        je      .help
        cmp     al,'H'
        je      .help
        stc
        ret
.u:     mov     byte [opt_u],1
        jmp     .loop
.help:  mov     byte [opt_help],1
        jmp     .loop
.ip:    mov     di,myip
        call    parse_ip
        jc      .bad
        mov     byte [ip_set],1
        jmp     .loop
.name:  call    take_name
        mov     byte [name_set],1
        jmp     .loop
.port:  call    parse_dec
        jc      .bad
        or      ax,ax
        jz      .bad
        xchg    ah,al
        mov     [myport],ax
        mov     byte [port_set],1
        jmp     .loop
.kbdbios:
        mov     byte [kbd_bios],1
        jmp     .loop
.nosti: mov     byte [nosti],1
        jmp     .loop
.shot:  mov     word [shot_want],640            ; /SHOT or /SHOT:kb
        cmp     byte [si],':'
        jne     .loop
        inc     si
        call    parse_dec
        jc      .bad
        cmp     ax,320
        jb      .bad
        cmp     ax,16384
        ja      .bad
        mov     [shot_want],ax
        jmp     .loop
.host:  mov     di,host_ip
        call    parse_ip
        jc      .bad
        mov     byte [host_mode],1
        jmp     .loop
.int:   call    parse_hex
        jc      .bad
        mov     [pktvec],al
        mov     byte [int_set],1
        jmp     .loop
.bad:   stc
        ret
.ok:    cmp     byte [port_set],0
        jne     .pdone
        mov     word [myport],((DEFPORT & 0FFh) << 8) | (DEFPORT >> 8)
.pdone: clc
        ret

match:                                          ; DI = keyword (0-term); CF=0 and SI past it if SI starts with it
        push    si
.m:     mov     al,[di]
        or      al,al
        jz      .yes
        cmp     al,[si]
        jne     .no
        inc     si
        inc     di
        jmp     short .m
.yes:   add     sp,2
        clc
        ret
.no:    pop     si
        stc
        ret

; cfgmatch: like match, but the keyword must be a whole word (followed by a
; space or tab), so HOSTNAME_ASSIGNED (written by the mTCP DHCP client) is
; not taken as HOSTNAME with the name "_ASSIGNED".
cfgmatch:
        push    si
        call    match
        jc      .no
        cmp     byte [si],' '
        je      .ok
        cmp     byte [si],9
        je      .ok
.no:    pop     si
        stc
        ret
.ok:    add     sp,2
        clc
        ret

skip_sp:
        cmp     byte [si],' '
        je      .s
        cmp     byte [si],9
        je      .s
        ret
.s:     inc     si
        jmp     short skip_sp

upcase_z:                                       ; uppercase the 0-terminated string at SI
        push    si
.u:     mov     al,[si]
        or      al,al
        jz      .d
        cmp     al,'a'
        jb      .n
        cmp     al,'z'
        ja      .n
        sub     byte [si],20h
.n:     inc     si
        jmp     short .u
.d:     pop     si
        ret

take_name:                                      ; copy up to 15 printable chars to myname
        mov     di,myname
        xor     cx,cx
.t:     mov     al,[si]
        cmp     al,' '
        jbe     .d
        cmp     cx,15
        jae     .skip
        mov     [di],al
        inc     di
        inc     cx
.skip:  inc     si
        jmp     short .t
.d:     mov     [namelen],cl
        ret

parse_dec:                                      ; SI -> AX, CF=1 if no digits or > 65535
        xor     ax,ax
        xor     cx,cx                           ; digit count
.d:     mov     bl,[si]
        sub     bl,'0'
        cmp     bl,9
        ja      .end
        mov     dx,10
        mul     dx
        jc      .bad
        xor     bh,bh
        add     ax,bx
        jc      .bad
        inc     si
        inc     cx
        jmp     short .d
.end:   jcxz    .bad
        clc
        ret
.bad:   stc
        ret

parse_hex:                                      ; SI -> AL (accepts 0X prefix and H suffix)
        cmp     word [si],'0X'
        jne     .h
        add     si,2
.h:     xor     dx,dx
        xor     cx,cx
.d:     mov     al,[si]
        cmp     al,'0'
        jb      .end
        cmp     al,'9'
        jbe     .dig
        cmp     al,'A'
        jb      .end
        cmp     al,'F'
        ja      .end
        sub     al,'A'-10
        jmp     short .add
.dig:   sub     al,'0'
.add:   push    cx
        mov     cl,4
        shl     dx,cl
        pop     cx
        or      dl,al
        inc     si
        inc     cx
        jmp     short .d
.end:   cmp     byte [si],'H'
        jne     .chk
        inc     si
.chk:   jcxz    .bad
        or      dh,dh
        jnz     .bad
        mov     al,dl
        clc
        ret
.bad:   stc
        ret

parse_ip:                                       ; SI -> 4 bytes at DI, CF=1 on error
        mov     bp,4
.o:     push    di
        call    parse_dec
        pop     di
        jc      .bad
        cmp     ax,255
        ja      .bad
        mov     [di],al
        inc     di
        dec     bp
        jz      .ok
        cmp     byte [si],'.'
        jne     .bad
        inc     si
        jmp     short .o
.ok:    clc
        ret
.bad:   stc
        ret

; --- mTCP configuration file (MTCPCFG): IPADDR, HOSTNAME, PACKETINT -------
read_mtcp_cfg:
        mov     si,k_env                        ; MTCPCFG= (mTCP)
        mov     cx,8
        call    find_env
        jnc     .found
        mov     si,k_env2                       ; MTCP_CFG= (accepted too)
        mov     cx,9
        call    find_env
        jnc     .found
        push    cs
        pop     es
        ret
.found: mov     si,di                           ; ES:SI = path
        mov     di,cfgpath
        mov     cx,79
.cp:    mov     al,[es:si]
        or      al,al
        jz      .cpd
        mov     [di],al
        inc     si
        inc     di
        loop    .cp
.cpd:   mov     byte [di],0
        push    cs
        pop     es
        mov     ax,3D00h
        mov     dx,cfgpath
        int     21h
        jc      .r
        mov     bx,ax
        mov     ah,3Fh
        mov     cx,CFGMAX
        mov     dx,cfgbuf
        int     21h
        pushf
        push    ax
        mov     ah,3Eh
        int     21h
        pop     cx
        popf
        jc      .r
        mov     bx,cx
        mov     byte [bx+cfgbuf],0
        mov     si,cfgbuf
        call    upcase_z
.line:  call    skip_sp
        cmp     byte [si],0
        je      .r
        mov     di,k_ipaddr
        call    cfgmatch
        jc      .l2
        call    skip_sp
        cmp     byte [ip_set],0
        jne     .eol
        mov     di,myip
        call    parse_ip
        jc      .eol
        mov     byte [ip_set],1
        jmp     short .eol
.l2:    mov     di,k_hostname
        call    cfgmatch
        jc      .l3
        call    skip_sp
        cmp     byte [name_set],0
        jne     .eol
        call    take_name
        mov     byte [name_set],1
        jmp     short .eol
.l3:    mov     di,k_packetint
        call    cfgmatch
        jc      .eol
        call    skip_sp
        cmp     byte [int_set],0
        jne     .eol
        call    parse_hex
        jc      .eol
        mov     [pktvec],al
        mov     byte [int_set],1
.eol:   lodsb                                   ; to the next line
        or      al,al
        jz      .r
        cmp     al,10
        jne     .eol
        jmp     short .line
.r:     ret

; find_env: DS:SI = "NAME=", CX = its length. CF=0 and ES:DI = value if found.
find_env:
        mov     es,[2Ch]
        xor     di,di
.var:   cmp     byte [es:di],0
        je      .none
        push    si
        push    di
        push    cx
        repe    cmpsb
        pop     cx
        je      .hit
        pop     di
        pop     si
.skip:  inc     di
        cmp     byte [es:di-1],0
        jne     .skip
        jmp     short .var
.hit:   add     sp,4                            ; DI now points after "NAME="
        clc
        ret
.none:  stc
        ret

; --- output -----------------------------------------------------------------
print:  mov     ah,9
        int     21h
        ret

putc:   mov     dl,al
        mov     ah,2
        int     21h
        ret

print_dec8:                                     ; AL
        xor     ah,ah
        mov     bl,100
        div     bl
        mov     bh,ah
        or      al,al
        jz      .t
        add     al,'0'
        call    putc
        mov     al,bh
        xor     ah,ah
        mov     bl,10
        div     bl
        add     al,'0'
        push    ax
        call    putc
        pop     ax
        mov     al,ah
        jmp     short .one
.t:     mov     al,bh
        xor     ah,ah
        mov     bl,10
        div     bl
        or      al,al
        jz      .u
        add     al,'0'
        push    ax
        call    putc
        pop     ax
.u:     mov     al,ah
.one:   add     al,'0'
        jmp     putc

print_dec16:                                    ; AX
        mov     bx,10
        xor     cx,cx
.d:     xor     dx,dx
        div     bx
        push    dx
        inc     cx
        or      ax,ax
        jnz     .d
.p:     pop     ax
        add     al,'0'
        push    cx
        call    putc
        pop     cx
        loop    .p
        ret

print_hex8:                                     ; AL
        push    ax
        mov     cl,4
        shr     al,cl
        call    .nib
        pop     ax
        and     al,0Fh
.nib:   add     al,'0'
        cmp     al,'9'
        jbe     .o
        add     al,7
.o:     jmp     putc

print_status:
        mov     dx,msg_ip
        call    print
        mov     si,myip
        mov     cx,4
.o:     lodsb
        push    cx
        push    si
        call    print_dec8
        pop     si
        pop     cx
        cmp     cx,1
        je      .od
        mov     al,'.'
        push    cx
        push    si
        call    putc
        pop     si
        pop     cx
.od:    loop    .o
        mov     dx,msg_port
        call    print
        mov     ax,[myport]
        xchg    ah,al
        call    print_dec16
        mov     dx,msg_name
        call    print
        mov     si,myname
        mov     cl,[namelen]
        xor     ch,ch
        jcxz    .nd
.n:     lodsb
        push    cx
        push    si
        call    putc
        pop     si
        pop     cx
        loop    .n
.nd:    mov     dx,msg_drv
        call    print
        mov     al,[pktvec]
        call    print_hex8
        mov     dx,msg_drv2
        call    print
        cmp     byte [host_mode],0
        je      .nh
        mov     dx,msg_host
        call    print
        mov     si,host_ip
        call    print_ip
        mov     dx,msg_crlf
        call    print
.nh:    ret

print_ip:                                       ; SI = 4 bytes
        mov     cx,4
.o:     lodsb
        push    cx
        push    si
        call    print_dec8
        pop     si
        pop     cx
        cmp     cx,1
        je      .od
        mov     al,'.'
        push    cx
        push    si
        call    putc
        pop     si
        pop     cx
.od:    loop    .o
        ret

; --- transient data ---------------------------------------------------------
opt_u     db    0
opt_help  db    0
shot_msg  db    0                     ; 1 on, 2 no XMS, 3 not enough XMS
ip_set    db    0
name_set  db    0
port_set  db    0
int_set   db    0
res_seg   dw    0
type_ip   db    08h,00h
type_arp  db    08h,06h
pkt_sig   db    'PKT DRVR'
k_ip      db    'IP:',0
k_name    db    'NAME:',0
k_port    db    'PORT:',0
k_int     db    'INT:',0
k_host    db    'HOST:',0
k_kbdbios db    'KBD:BIOS',0
k_nosti   db    'NOSTI',0
k_shot    db    'SHOT',0
shot_want dw    0
kbd_bios  db    0
k_env     db    'MTCPCFG='
k_env2    db    'MTCP_CFG='
k_ipaddr  db    'IPADDR',0
k_hostname db   'HOSTNAME',0
k_packetint db  'PACKETINT',0

msg_banner  db  'Easy DOS Agent 0.4  (C) 2026 Daniel Szentmiklosi, GPLv3',13,10,'$'
msg_usage   db  'Usage: EDA [/IP:a.b.c.d] [/NAME:name] [/PORT:n] [/INT:60] [/HOST:a.b.c.d] [/KBD:BIOS]',13,10
            db  '       [/SHOT[:kb]] [/U]',13,10
            db  '  Without /IP the address, name and packet driver INT are read',13,10
            db  '  from the mTCP configuration file (MTCPCFG), e.g. after DHCP.',13,10
            db  '  /HOST:a.b.c.d calls home to that PC (behind NAT). With 86Box SLiRP (10.0.2.x)',13,10
            db  '  this is automatic: the PC is 10.0.2.2.',13,10
            db  '  /KBD:BIOS types only through the BIOS buffer (no keyboard controller).',13,10
            db  '  /SHOT: PrtSc copies the screen into XMS (640 KB, or kb), for the host',13,10
            db  '  to fetch later (dos_screenshot with saved).',13,10
            db  '  /U removes the agent from memory.',13,10,'$'
msg_already db  'The agent is already installed. Use EDA /U to remove it.',13,10,'$'
msg_notinst db  'The agent is not installed.',13,10,'$'
msg_otherver db 'An early test version of the agent is in memory. Remove it once with the',13,10
            db  'EDA.COM it was loaded from (EDA /U); later versions remove each other.',13,10,'$'
msg_wait    db  'The agent is busy (chat window open?). Close it and try again.',13,10,'$'
msg_noip    db  'No IP address. Give /IP:a.b.c.d or set MTCPCFG (run DHCP first).',13,10,'$'
msg_nodrv   db  'No packet driver found (INT 60h-80h). Load the card',27h,'s packet driver first.',13,10,'$'
msg_notether db 'The packet driver is not an Ethernet driver.',13,10,'$'
msg_access  db  'The packet driver refused the IP or ARP type (already in use?).',13,10,'$'
msg_cant    db  'Cannot remove: another program has hooked INT 08h, 13h, 28h, 2Fh or the packet driver after the agent.',13,10,'$'
msg_removed db  'Agent removed from memory.',13,10,'$'
msg_busy    db  'A network program (e.g. Easy Commander) still uses the packet driver',13,10
            db  'through the agent. Quit it first, then try again.',13,10,'$'
msg_ip      db  'Listening on $'
msg_port    db  ' UDP port $'
msg_name    db  ', name $'
msg_drv     db  ', packet driver INT $'
msg_drv2    db  'h',13,10,'$'
msg_host    db  'Calling home to $'
msg_hostself db 'The /HOST: address is this machine',27h,'s own address. Give the PC',27h,'s address',13,10
            db  '(with 86Box SLiRP it is 10.0.2.2, and EDA uses it without /HOST:).',13,10,'$'
msg_crlf    db  13,10,'$'
msg_shot1   db  'Screenshot key: PrtSc, $'
msg_shot1b  db  ' KB of XMS kept for it.',13,10,'$'
msg_shot2   db  '/SHOT: no XMS memory (HIMEM.SYS needed), screenshot key off.',13,10,'$'
msg_shot3   db  '/SHOT: not enough free XMS memory, screenshot key off.',13,10,'$'

cfgpath   times 80 db 0
CFGMAX    equ   32000                 ; mTCP files with many comments; DHCP writes at the end
cfgbuf:                                         ; file buffer, beyond the end of the program
