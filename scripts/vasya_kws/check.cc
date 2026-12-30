#include "vasya_detector.h"
#include <cassert>
#include <cstdio>
#include <vector>
int main(){
 VasyaDetector detector;
 unsigned size;
 while(fread(&size,4,1,stdin)==1){
  std::vector<int16_t> x(size);
  assert(fread(x.data(),2,size,stdin)==size);
  detector.Reset();int n=0;
  for(unsigned i=0;i<size;i+=480)n+=detector.Feed(x.data()+i,std::min(480u,size-i));
  assert(detector.Stats().blocks > 0);
  printf("%d\n",n);
 }
}
