import socket,struct,threading,http.server,socketserver,os
Z={'ornek.com':['198.51.100.20'],'api.ornek.com':['198.51.100.21'],'diger.com':['198.51.100.30']}
def ans(q):
    i=12;L=[]
    while q[i]: L.append(q[i+1:i+1+q[i]].decode());i+=q[i]+1
    t=struct.unpack('>H',q[i+1:i+3])[0]; qs=q[12:i+5]
    a=Z.get('.'.join(L).lower(),[]) if t==1 else []
    return q[:2]+b'\x81\x80'+struct.pack('>HHHH',1,len(a),0,0)+qs+b''.join(b'\xc0\x0c'+struct.pack('>HHIH',1,1,60,4)+socket.inet_aton(x) for x in a)
def u():
    s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.bind(('203.0.113.10',53))
    while 1:
        q,a=s.recvfrom(4096);s.sendto(ans(q),a)
def t():
    s=socket.socket();s.setsockopt(1,2,1);s.bind(('203.0.113.10',53));s.listen()
    while 1:
        c,_=s.accept();n=struct.unpack('>H',c.recv(2))[0];r=ans(c.recv(n));c.sendall(struct.pack('>H',len(r))+r);c.close()
def e():
    s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.bind(('0.0.0.0',7777))
    while 1:
        q,a=s.recvfrom(65535);s.sendto(a[0].encode()+b' '+str(len(q)).encode(),a)
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(s):
        if s.path=='/big':
            s.send_response(200);s.send_header('Content-Length',str(300<<20));s.end_headers()
            b=bytes(1<<20)
            for _ in range(300): s.wfile.write(b)
            return
        b=s.client_address[0].encode();s.send_response(200);s.send_header('Content-Length',str(len(b)));s.end_headers();s.wfile.write(b)
    def do_POST(s):
        import hashlib
        b=s.rfile.read(int(s.headers['Content-Length']));r=hashlib.sha256(b).hexdigest().encode();s.send_response(200);s.send_header('Content-Length',str(len(r)));s.end_headers();s.wfile.write(r)
    def log_message(*a):pass
class T(socketserver.ThreadingMixIn,http.server.HTTPServer):pass
for f in(u,t,e):threading.Thread(target=f,daemon=True).start()
T(('0.0.0.0',80),H).serve_forever()
