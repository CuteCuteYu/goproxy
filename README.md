# 使用go编写的支持http和tcp的转发工具
## 使用方法
1. 设置config.ini的地址和协议类型
2. go build -ldflags="-s -w" -o myproxy.exe
3. 直接打开即可
## go依赖
```
require gopkg.in/ini.v1 v1.67.0 // indirect
```
也可以直接```go mod init```
